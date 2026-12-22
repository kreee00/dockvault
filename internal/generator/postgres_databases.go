package generator

import (
	"context"
	"fmt"
	"path"
	"strings"

	"dockvault/internal/backup"
	"dockvault/internal/detector"
)

// listDatabasesSQL lists every database a dump can actually connect to,
// skipping template0/template1.
const listDatabasesSQL = "SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY datname"

// ExpandPostgresDatabases turns one postgres job into one job per
// database in its container. POSTGRES_DB only names the database the
// image created at first boot; applications commonly create more in the
// same container, and a job that dumps only POSTGRES_DB silently skips
// them.
//
// Each per-database job keeps the original's settings and gets:
//   - Name: postgres_<database>, the name the detector gives a job for
//     that database (see detector.GenerateJobName) - so the POSTGRES_DB
//     job keeps exactly the name, and Drive folder, it had before. A job
//     whose name wasn't derived from POSTGRES_DB gets _<database>
//     appended instead.
//   - GoogleDrivePath: the same parent folder, with that new name as the
//     last segment - the standard /<env>/<host>/postgres/<job_name>/
//     layout, so retention, `list`, `tree` and `restore` treat each
//     database as an ordinary job
//   - Database: the database it dumps and restores
//
// The "postgres" maintenance database is skipped when other databases
// exist, unless it is the job's own POSTGRES_DB.
//
// If the container holds just one database, the original job is returned
// unchanged (with Database set only if that database isn't POSTGRES_DB),
// so single-database hosts keep their existing job names and Drive
// folders. If the databases can't be listed (container stopped, missing
// credentials), the original job is returned with a non-nil error that
// callers should show as a warning, not a failure.
func ExpandPostgresDatabases(ctx context.Context, dc backup.DockerClient, job *backup.Job) ([]*backup.Job, error) {
	if job.BackupType != detector.ServicePostgres || job.ContainerName == "" || job.Database != "" {
		return []*backup.Job{job}, nil
	}
	user := job.Credentials["POSTGRES_USER"]
	if user == "" {
		return []*backup.Job{job}, fmt.Errorf("can't list databases in %s: no POSTGRES_USER detected", job.ContainerName)
	}
	connectDB := job.Credentials["POSTGRES_DB"]
	if connectDB == "" {
		connectDB = "postgres"
	}
	env := map[string]string{}
	if pw := job.Credentials["POSTGRES_PASSWORD"]; pw != "" {
		env["PGPASSWORD"] = pw
	}

	out, err := dc.Exec(ctx, job.ContainerName, []string{"psql", "-U", user, "-d", connectDB, "-At", "-c", listDatabasesSQL}, env, nil)
	if err != nil {
		return []*backup.Job{job}, fmt.Errorf("can't list databases in %s, keeping a single job for POSTGRES_DB: %w", job.ContainerName, err)
	}

	dbs := selectDatabases(strings.Split(string(out), "\n"), job.Credentials["POSTGRES_DB"])
	switch len(dbs) {
	case 0:
		return []*backup.Job{job}, nil
	case 1:
		if dbs[0] != job.Credentials["POSTGRES_DB"] {
			job.Database = dbs[0]
		}
		return []*backup.Job{job}, nil
	}

	jobs := make([]*backup.Job, 0, len(dbs))
	parent := path.Dir(strings.TrimSuffix(job.GoogleDrivePath, "/"))
	primary := job.Credentials["POSTGRES_DB"]
	nameFromPrimary := primary != "" && job.Name == detector.SanitizeName(detector.ServicePostgres+"_"+primary)
	for _, db := range dbs {
		j := *job
		j.Credentials = make(map[string]string, len(job.Credentials))
		for k, v := range job.Credentials {
			j.Credentials[k] = v
		}
		if nameFromPrimary {
			j.Name = detector.SanitizeName(detector.ServicePostgres + "_" + db)
		} else {
			j.Name = detector.SanitizeName(job.Name + "_" + db)
		}
		j.GoogleDrivePath = RenameRemotePath(parent, j.Name)
		j.Database = db
		jobs = append(jobs, &j)
	}
	return jobs, nil
}

// selectDatabases trims psql's one-name-per-line output and drops the
// "postgres" maintenance database when others exist (unless primary - the
// job's POSTGRES_DB - is "postgres" itself).
func selectDatabases(lines []string, primary string) []string {
	var all []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			all = append(all, l)
		}
	}
	if len(all) <= 1 {
		return all
	}
	out := make([]string, 0, len(all))
	for _, db := range all {
		if db == "postgres" && primary != "postgres" {
			continue
		}
		out = append(out, db)
	}
	return out
}

// RenameRemotePath returns the standard job folder for jobName under
// parent (the /<env>/<host>/<service> part of a GoogleDrivePath).
func RenameRemotePath(parent, jobName string) string {
	return path.Join(parent, strings.ToLower(jobName)) + "/"
}

// DisambiguateJobNames renames any job whose name repeats an earlier
// one's to <name>_<container>, moving its Drive folder with it - two
// Postgres containers can each hold a database of the same name, and
// both would otherwise share one job directory and Drive folder (the
// later silently overwriting the earlier). Returns the renamed jobs'
// original names, for the caller to report.
func DisambiguateJobNames(jobs []*backup.Job) []string {
	seen := make(map[string]bool, len(jobs))
	var renamed []string
	for _, j := range jobs {
		if seen[j.Name] && j.ContainerName != "" {
			old := j.Name
			j.Name = detector.SanitizeName(j.Name + "_" + j.ContainerName)
			j.GoogleDrivePath = RenameRemotePath(path.Dir(strings.TrimSuffix(j.GoogleDrivePath, "/")), j.Name)
			renamed = append(renamed, old)
		}
		seen[j.Name] = true
	}
	return renamed
}
