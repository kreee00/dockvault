package tests

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dockvault/internal/backup"
	"dockvault/internal/backup/postgres"
	"dockvault/internal/generator"
	"dockvault/internal/utils"
	"dockvault/internal/workspace"
)

func pgJob() *backup.Job {
	return &backup.Job{
		Name:            "postgres_digital_dashboard_db",
		BackupType:      "postgres",
		ContainerName:   "postgres-db-1",
		Credentials:     map[string]string{"POSTGRES_USER": "admin", "POSTGRES_PASSWORD": "pw", "POSTGRES_DB": "digital_dashboard_db"},
		GoogleDrivePath: "/prod/host/postgres/postgres_digital_dashboard_db/",
	}
}

// The dump is streamed through gzip into the archive: what lands in the
// uploaded file must decompress back to exactly what pg_dump wrote.
func TestPostgresBackup_StreamsDumpThroughGzip(t *testing.T) {
	dump := strings.Repeat("INSERT INTO t VALUES (1);\n", 1000)
	mockDocker := &mockDockerClient{execOutput: []byte(dump)}
	var got string
	mockRclone := &mockRcloneClient{}
	job := pgJob()

	// Read the archive while it still exists (the executor's temp dir is
	// removed when Backup returns).
	exec := postgres.New(mockDocker, &capturingRclone{mockRcloneClient: mockRclone, onUpload: func(local string) {
		if !strings.HasSuffix(local, ".sql.gz") {
			return
		}
		f, err := os.Open(local)
		if err != nil {
			t.Fatalf("open archive: %v", err)
		}
		defer f.Close()
		zr, err := gzip.NewReader(f)
		if err != nil {
			t.Fatalf("archive isn't gzip: %v", err)
		}
		b, _ := io.ReadAll(zr)
		got = string(b)
	}})

	if err := exec.Backup(context.Background(), job); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if got != dump {
		t.Errorf("decompressed archive is %d bytes, want the %d-byte dump unchanged", len(got), len(dump))
	}
	if job.LastBackupFile == "" || job.LastBackupSize == 0 {
		t.Errorf("LastBackupFile=%q LastBackupSize=%d, want both set after success", job.LastBackupFile, job.LastBackupSize)
	}
}

type capturingRclone struct {
	*mockRcloneClient
	onUpload func(local string)
}

func (c *capturingRclone) Upload(ctx context.Context, localPath, remotePath string) error {
	c.onUpload(localPath)
	return c.mockRcloneClient.Upload(ctx, localPath, remotePath)
}

func TestPostgresBackup_UsesJobDatabaseOverPOSTGRES_DB(t *testing.T) {
	mockDocker := &mockDockerClient{execOutput: []byte("-- dump\n")}
	job := pgJob()
	job.Database = "pkn155_analytics"

	if err := postgres.New(mockDocker, &mockRcloneClient{}).Backup(context.Background(), job); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	cmd := mockDocker.execCalls[0].Cmd
	if cmd[len(cmd)-1] != "pkn155_analytics" {
		t.Errorf("pg_dump cmd = %v, want it to dump job.Database", cmd)
	}
}

func TestPostgresBackup_DumpFailureUploadsNothing(t *testing.T) {
	mockRclone := &mockRcloneClient{}
	job := pgJob()
	err := postgres.New(&mockDockerClient{execErr: errors.New("pg_dump: connection refused")}, mockRclone).Backup(context.Background(), job)
	if err == nil {
		t.Fatal("want an error when pg_dump fails")
	}
	if mockRclone.uploadCalled {
		t.Error("nothing should be uploaded when the dump fails")
	}
}

func TestUploadArchive_RejectsArchiveBelowMinBackupBytes(t *testing.T) {
	mockRclone := &mockRcloneClient{}
	job := pgJob()
	job.MinBackupBytes = 1 << 20
	job.LocalBackupDir = t.TempDir()
	job.LocalRetentionCount = 5

	err := postgres.New(&mockDockerClient{execOutput: []byte("-- tiny\n")}, mockRclone).Backup(context.Background(), job)
	if err == nil || !strings.Contains(err.Error(), "suspiciously small") {
		t.Fatalf("err = %v, want a 'suspiciously small' failure", err)
	}
	if mockRclone.uploadCalled {
		t.Error("a below-minimum archive must not be uploaded")
	}
	if entries, _ := os.ReadDir(filepath.Join(job.LocalBackupDir, job.Name)); len(entries) != 0 {
		t.Errorf("a below-minimum archive must not be kept locally either, found %d files", len(entries))
	}
}

func TestUploadArchive_HashMismatchDeletesRemoteCopy(t *testing.T) {
	mockRclone := &mockRcloneClient{hashsumOverride: "deadbeef"}
	job := pgJob()

	err := postgres.New(&mockDockerClient{execOutput: []byte("-- dump\n")}, mockRclone).Backup(context.Background(), job)
	if err == nil || !strings.Contains(err.Error(), "bad upload removed") {
		t.Fatalf("err = %v, want an integrity failure noting the removal", err)
	}
	if len(mockRclone.deleteCalls) != 2 {
		t.Fatalf("deleteCalls = %v, want the archive and its manifest", mockRclone.deleteCalls)
	}
	if !strings.HasSuffix(mockRclone.deleteCalls[0], ".sql.gz") || !strings.HasPrefix(mockRclone.deleteCalls[0], job.GoogleDrivePath) {
		t.Errorf("first delete = %q, want the uploaded archive under %s", mockRclone.deleteCalls[0], job.GoogleDrivePath)
	}
}

func TestUploadArchive_RecordsLocalCopyPath(t *testing.T) {
	job := pgJob()
	job.LocalBackupDir = t.TempDir()
	job.LocalRetentionCount = 3
	if err := postgres.New(&mockDockerClient{execOutput: []byte("-- dump\n")}, &mockRcloneClient{}).Backup(context.Background(), job); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if job.LastBackupLocal == "" {
		t.Fatal("LastBackupLocal empty, want the retained copy's path")
	}
	if _, err := os.Stat(job.LastBackupLocal); err != nil {
		t.Errorf("retained copy missing: %v", err)
	}
}

func TestExpandPostgresDatabases_OneJobPerDatabase(t *testing.T) {
	dc := &mockDockerClient{execOutput: []byte("digital_dashboard_db\npkn155_analytics\npostgres\nNKTR-pv\n")}
	jobs, err := generator.ExpandPostgresDatabases(context.Background(), dc, pgJob())
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	// The POSTGRES_DB job keeps its name and Drive folder; the others are
	// named the way the detector would have named them.
	want := map[string]string{
		"postgres_digital_dashboard_db": "/prod/host/postgres/postgres_digital_dashboard_db/",
		"postgres_pkn155_analytics":     "/prod/host/postgres/postgres_pkn155_analytics/",
		"postgres_nktr_pv":              "/prod/host/postgres/postgres_nktr_pv/",
	}
	if len(jobs) != len(want) {
		t.Fatalf("got %d jobs, want %d (postgres maintenance db skipped)", len(jobs), len(want))
	}
	for _, j := range jobs {
		path, ok := want[j.Name]
		if !ok {
			t.Errorf("unexpected job %q", j.Name)
			continue
		}
		if j.GoogleDrivePath != path {
			t.Errorf("%s: GoogleDrivePath = %q, want %q", j.Name, j.GoogleDrivePath, path)
		}
		if j.Database == "" {
			t.Errorf("%s: Database unset", j.Name)
		}
	}
	// Credentials must be copies, not a shared map.
	jobs[0].Credentials["POSTGRES_USER"] = "changed"
	if jobs[1].Credentials["POSTGRES_USER"] != "admin" {
		t.Error("expanded jobs share one Credentials map")
	}
}

func TestExpandPostgresDatabases_NonDBJobNameGetsSuffix(t *testing.T) {
	dc := &mockDockerClient{execOutput: []byte("a\nb\n")}
	job := pgJob()
	job.Name = "postgres_user_backup"
	delete(job.Credentials, "POSTGRES_DB")
	jobs, _ := generator.ExpandPostgresDatabases(context.Background(), dc, job)
	if len(jobs) != 2 || jobs[0].Name != "postgres_user_backup_a" || jobs[1].Name != "postgres_user_backup_b" {
		t.Errorf("names = %v, want postgres_user_backup_a/_b", []string{jobs[0].Name, jobs[1].Name})
	}
}

func TestDisambiguateJobNames(t *testing.T) {
	a := &backup.Job{Name: "postgres_app", ContainerName: "pg-one", GoogleDrivePath: "/p/h/postgres/postgres_app/"}
	b := &backup.Job{Name: "postgres_app", ContainerName: "pg-two", GoogleDrivePath: "/p/h/postgres/postgres_app/"}
	renamed := generator.DisambiguateJobNames([]*backup.Job{a, b})
	if a.Name != "postgres_app" {
		t.Errorf("first job renamed to %q, want it untouched", a.Name)
	}
	if b.Name != "postgres_app_pg_two" || b.GoogleDrivePath != "/p/h/postgres/postgres_app_pg_two/" {
		t.Errorf("second job = %q %q, want postgres_app_pg_two in its own folder", b.Name, b.GoogleDrivePath)
	}
	if len(renamed) != 1 {
		t.Errorf("renamed = %v, want one entry", renamed)
	}
}

func TestExpandPostgresDatabases_SingleDatabaseKeepsJobUnchanged(t *testing.T) {
	dc := &mockDockerClient{execOutput: []byte("digital_dashboard_db\npostgres\n")}
	jobs, err := generator.ExpandPostgresDatabases(context.Background(), dc, pgJob())
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	want := pgJob()
	if len(jobs) != 1 || jobs[0].Name != want.Name || jobs[0].GoogleDrivePath != want.GoogleDrivePath || jobs[0].Database != "" {
		t.Errorf("got %+v, want the original single job untouched", jobs[0])
	}
}

func TestExpandPostgresDatabases_ListFailureFallsBackToSingleJob(t *testing.T) {
	dc := &mockDockerClient{execErr: errors.New("container is not running")}
	jobs, err := generator.ExpandPostgresDatabases(context.Background(), dc, pgJob())
	if err == nil {
		t.Error("want a warning error when databases can't be listed")
	}
	if len(jobs) != 1 || jobs[0].Name != pgJob().Name {
		t.Errorf("got %d jobs, want the original job as fallback", len(jobs))
	}
}

func TestExpandPostgresDatabases_IgnoresOtherTypes(t *testing.T) {
	dc := &mockDockerClient{}
	job := &backup.Job{Name: "m", BackupType: "mysql", ContainerName: "c"}
	jobs, err := generator.ExpandPostgresDatabases(context.Background(), dc, job)
	if err != nil || len(jobs) != 1 || len(dc.execCalls) != 0 {
		t.Errorf("non-postgres job: jobs=%d err=%v execCalls=%d, want passthrough with no exec", len(jobs), err, len(dc.execCalls))
	}
}

func TestJobRoundTrip_DatabaseAndMinBackupBytes(t *testing.T) {
	ws, err := workspace.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := pgJob()
	job.Name = "postgres_pkn155_analytics"
	job.Database = "pkn155_analytics"
	job.MinBackupBytes = 4096
	if err := ws.SaveJob(job); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	got, err := ws.LoadJob(job.Name)
	if err != nil {
		t.Fatalf("LoadJob: %v", err)
	}
	if got.Database != "pkn155_analytics" || got.MinBackupBytes != 4096 {
		t.Errorf("round trip: Database=%q MinBackupBytes=%d", got.Database, got.MinBackupBytes)
	}
}

func TestConfig_LocalBackupOnDefaultsToEnabled(t *testing.T) {
	ws, err := workspace.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := ws.LoadConfig()
	if !cfg.LocalBackupOn() {
		t.Error("a workspace with no config.json should keep local copies")
	}
	off := false
	cfg.LocalBackupEnabled = &off
	if err := ws.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	cfg, _ = ws.LoadConfig()
	if cfg.LocalBackupOn() {
		t.Error("local_backup_enabled=false didn't survive a save/load")
	}
}

func TestIsGoogleChatURL(t *testing.T) {
	cases := map[string]bool{
		"https://chat.googleapis.com/v1/spaces/AAA/messages?key=k&token=t": true,
		"https://hooks.slack.com/services/x":                               false,
		"https://example.com/chat.googleapis.com":                          false,
		"": false,
	}
	for u, want := range cases {
		if got := utils.IsGoogleChatURL(u); got != want {
			t.Errorf("IsGoogleChatURL(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestFormatRunSummaryText(t *testing.T) {
	s := utils.RunSummary{
		Host:        "ers-db-01",
		Environment: "prod",
		Started:     time.Date(2026, 12, 22, 2, 0, 0, 0, time.Local),
		Elapsed:     95 * time.Second,
		LocalCopies: false,
		Succeeded:   1,
		Failed:      1,
		Jobs: []utils.JobSummary{
			{Name: "pg-a", Status: "success", SizeBytes: 12_300_000, Elapsed: "4.2s"},
			{Name: "pg-b", Status: "failure", Error: "pg_dump: boom\nsecond line\n" + strings.Repeat("x", 5000)},
		},
	}
	text := utils.FormatRunSummaryText(s)
	for _, want := range []string{"ers-db-01", "(prod)", "1/2 succeeded", "*1 failed*", "local copies off", "`pg-a`: 12.3 MB (4.2s)", "`pg-b`: pg_dump: boom"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "second line") {
		t.Error("only the first line of an error belongs in the summary")
	}
	if len([]rune(text)) > 4000 {
		t.Errorf("summary is %d chars, over Google Chat's limit", len([]rune(text)))
	}
}
