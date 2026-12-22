# Signing DockVault's Windows builds (free, via SignPath)

Windows 11's **Smart App Control (SAC)** blocks a freshly built
`dockvault.exe` because it isn't signed by a certificate chaining to a
Microsoft-trusted CA. SAC has no per-app allowlist and no "run anyway"
prompt, so running DockVault there without turning SAC off takes a
genuinely trusted signature.

**[SignPath Foundation](https://signpath.org/)** signs open-source projects
**free of charge**, subject to its
[conditions](https://signpath.org/terms.html) and its approval of the
project. This guide connects it to the `release` GitHub Actions workflow.

**Whose name is on the signature?** The certificate is issued to
**SignPath Foundation**, so Windows shows *SignPath Foundation* as the
verified publisher. "Akram Faisal" stays in the file's own metadata
(Properties → Details: company and copyright). Having your own name as the
verified publisher requires buying a certificate in that name.

Until setup is done, the workflow still builds and releases everything,
with the Windows binaries unsigned and a warning on the run and release.

## What the workflow does

`.github/workflows/release.yml`:

1. Builds `dockvault` for Linux, macOS, and Windows (amd64 + arm64). The
   release version is stamped into the Windows metadata, which otherwise
   comes from `winres/winres.json`.
2. **If the repo variable `SIGNPATH_ORGANIZATION_ID` is set**, sends both
   Windows `.exe` files to SignPath as one signing request, waits up to
   4 hours for it to be approved, and swaps the signed files in.
3. Publishes a GitHub release with checksums when you push a `v*` tag.

## One-time setup

### 1. Meet the conditions before applying

- [ ] The release workflow and the README's **Code signing policy** section
      are on `main`.
- [ ] At least one GitHub release with Windows binaries exists. SignPath
      requires the project to be already released in the form to be signed;
      an unsigned release is fine (see [Cut a release](#cut-a-release)).
- [ ] Two-factor authentication is on for your GitHub account (and later
      for SignPath).

SignPath also checks the project's reputation, with no published
threshold, so a new project can be turned down.

### 2. Apply

Apply at <https://signpath.org/apply> with the repo
`https://github.com/kreee00/dockvault`. Once approved you get a SignPath
organization; note its **Organization ID** (a GUID).

### 3. Install the SignPath GitHub App

<https://github.com/apps/signpath> → **Install** → select
`kreee00/dockvault`.

### 4. Configure SignPath

Some of this may already be set up for you on approval.

1. **Trusted build system**: add the predefined **GitHub.com** system, then
   link it to the project.
2. **Project**: slug `dockvault`.
3. **Artifact configuration**: slug `initial`, with this content. GitHub
   wraps artifacts in a ZIP, so the root must be `<zip-file>`:

   ```xml
   <artifact-configuration xmlns="http://signpath.io/artifact-configuration/v1">
     <parameters>
       <parameter name="version" required="true" />
     </parameters>
     <zip-file>
       <pe-file path="dockvault-windows-amd64.exe" product-name="DockVault" product-version="${version}">
         <authenticode-sign />
       </pe-file>
       <pe-file path="dockvault-windows-arm64.exe" product-name="DockVault" product-version="${version}">
         <authenticode-sign />
       </pe-file>
     </zip-file>
   </artifact-configuration>
   ```

4. **Signing policy**: slug `release-signing`, with you as approver. A
   `test-signing` policy uses an untrusted test certificate: good for
   proving the pipeline, but SAC still blocks the result.
5. **API token**: create one for a user with submitter permission on the
   signing policy.

### 5. Add the settings to GitHub

```bash
gh secret set SIGNPATH_API_TOKEN          # prompts, so the token stays out of shell history
gh variable set SIGNPATH_ORGANIZATION_ID --body "<organization GUID>"
```

The organization ID is an identifier, not a secret. If your slugs differ
from the ones above, also set the variables `SIGNPATH_PROJECT_SLUG`,
`SIGNPATH_POLICY_SLUG` or `SIGNPATH_ARTIFACT_CONFIG`.

## Cut a release

```bash
git tag v2.1.0
git push origin v2.1.0
```

With signing on, **approve the signing request in SignPath** while the
workflow waits. Then check the downloaded exe: Properties → Digital
Signatures should list **SignPath Foundation**.

To rehearse without releasing, use **Run workflow** in the Actions tab; the
binaries come back as run artifacts.

## Alternative: sign locally with your own certificate

If you hold a trusted code-signing certificate in the Windows certificate
store:

```powershell
go build -o bin\dockvault.exe .\cmd\dockvault
.\scripts\sign-windows.ps1 -Path bin\dockvault.exe
```

The script selects a certificate by subject (`CN=Akram Faisal` by default)
or `-Thumbprint`. A **self-signed** certificate will sign but **won't**
satisfy Smart App Control.

## Developing without signing

On a SAC machine, run the toolchain in Docker, which is unaffected:

```bash
docker run --rm -v "${PWD}:/src" -w /src golang:1.22 go test ./...
```

DockVault's production target is Linux servers, where SAC doesn't exist.
