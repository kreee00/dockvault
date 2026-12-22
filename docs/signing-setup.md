# Signing DockVault's Windows builds (free, via SignPath)

Windows 11's **Smart App Control (SAC)** blocks any `.exe` that isn't
signed by a certificate chaining to a Microsoft-trusted CA — including a
freshly built `dockvault.exe`. SAC has no per-app allowlist and no "run
anyway" prompt, so the only way to run DockVault on a SAC-enforcing
machine (without turning SAC off) is a genuinely trusted signature.

**[SignPath Foundation](https://signpath.org/)** issues trusted
code-signing certificates **free of charge** to open-source projects.
DockVault qualifies (public GitHub repo, MIT license). This guide wires
SignPath into the `release` GitHub Actions workflow so every tagged
release produces Windows binaries signed as **Akram Faisal**.

You only do this once. Until it's done, the workflow still builds and
releases everything — the Windows binaries are just unsigned (and SAC
will block them), with a warning on the run and the release.

---

## What the workflow already does

`.github/workflows/release.yml`:

1. Builds `dockvault` for Linux, macOS, and Windows (amd64 + arm64).
   The Windows `.exe` already embeds publisher metadata (CompanyName
   "Akram Faisal", copyright, version) from
   `cmd/dockvault/rsrc_windows_*.syso` — regenerate those with
   `make winres` after editing `winres/winres.json`.
2. **If signing is configured** (see below), uploads each Windows `.exe`
   to SignPath, waits for the signed file, and swaps it into the release.
3. Publishes a GitHub release with checksums when you push a `v*` tag.

Signing turns on automatically once the repo variable
`SIGNPATH_ORGANIZATION_ID` is set — no workflow edits needed.

---

## One-time setup

### 1. Apply to SignPath Foundation

1. Go to <https://signpath.org/apply> and apply for the open-source
   program with the repo `https://github.com/kreee00/dockvault`.
2. When approved you get a **SignPath organization**. Note its
   **Organization ID** (a GUID, shown in the SignPath dashboard URL and
   under Settings).

### 2. Install the SignPath GitHub App

SignPath verifies that each signing request really came from this repo's
GitHub Actions. Install its GitHub App and grant it access to
`kreee00/dockvault`:

- <https://github.com/apps/signpath> → **Install** → select the repo.

### 3. Create the SignPath project, artifact config, and policy

In the SignPath dashboard:

1. **Project** — create one with slug **`dockvault`** (or any slug; if you
   change it, set the repo variable `SIGNPATH_PROJECT_SLUG` to match).
2. **Trusted build system** — link it to GitHub Actions for this repo
   (SignPath walks you through this; it's what the GitHub App enables).
3. **Artifact configuration** — the default one, slug **`initial`**, signs
   a single uploaded `.exe` as-is. That's what the workflow expects. If
   yours has a different slug, set `SIGNPATH_ARTIFACT_CONFIG`.
4. **Signing policy** — create one with slug **`release-signing`** (or set
   `SIGNPATH_POLICY_SLUG`). For first tests you can point the workflow at
   a `test-signing` policy, which signs with a non-trusted test
   certificate (SAC will still block those — use it only to prove the
   pipeline works, then switch to `release-signing`).

### 4. Add the API token + organization ID to GitHub

In SignPath: **Settings → API Tokens → create a CI token**.

Then in the GitHub repo (**Settings → Secrets and variables → Actions**):

| Kind         | Name                        | Value                                  |
| ------------ | --------------------------- | -------------------------------------- |
| **Secret**   | `SIGNPATH_API_TOKEN`        | the SignPath CI API token              |
| **Variable** | `SIGNPATH_ORGANIZATION_ID`  | your SignPath organization GUID        |
| Variable _(optional)_ | `SIGNPATH_PROJECT_SLUG`     | project slug if not `dockvault`        |
| Variable _(optional)_ | `SIGNPATH_POLICY_SLUG`      | policy slug if not `release-signing`   |
| Variable _(optional)_ | `SIGNPATH_ARTIFACT_CONFIG`  | artifact-config slug if not `initial`  |

The organization ID is **not a secret** (it's just an identifier), so a
repo variable is fine and keeps the Actions log readable.

### 5. Cut a release

```bash
git tag v2.1.0
git push origin v2.1.0
```

The workflow builds, sends the two Windows `.exe` files to SignPath, and
attaches the signed binaries to the `v2.1.0` release. Download
`dockvault-windows-amd64.exe`, check its Properties → Digital Signatures
tab shows **Akram Faisal**, and it will run under Smart App Control.

To rehearse without releasing, run the workflow from the **Actions** tab
(**Run workflow**); the signed binaries come back as run artifacts.

---

## Alternative: sign locally with your own certificate

If you already hold a trusted code-signing certificate (in the Windows
certificate store), you can sign a local build without GitHub Actions:

```powershell
go build -o bin\dockvault.exe .\cmd\dockvault
.\scripts\sign-windows.ps1 -Path bin\dockvault.exe
```

`scripts/sign-windows.ps1` selects a code-signing cert by subject
(`CN=Akram Faisal` by default) or `-Thumbprint`, signs with SHA-256, and
timestamps the signature. A **self-signed** certificate will sign but
**won't** satisfy Smart App Control — only a certificate chaining to a
Microsoft-trusted CA (such as SignPath's) does.

---

## Developing without signing

You don't need any of this just to build and test. On a SAC machine,
run the toolchain in Docker, which is unaffected:

```bash
docker run --rm -v "${PWD}:/src" -w /src golang:1.22 go test ./...
```

DockVault's production target is Linux servers, where SAC doesn't exist.
