# Installing aegisctl

Each Aegis release from v0.3.0 on publishes `aegisctl` for Linux, macOS and
Windows, on amd64 and arm64, on its
[GitHub release](https://github.com/Yelethe1st/aegis/releases). Every
release carries:

| File | What it is |
| --- | --- |
| `aegisctl_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) | The binary, with the licence and README |
| `aegisctl_<version>_<os>_<arch>.cdx.json` | Its CycloneDX SBOM |
| `checksums.txt` | SHA-256 of every archive and SBOM |
| `checksums.txt.sigstore.json` | A keyless Cosign signature of `checksums.txt` by this repository's release workflow |

Each archive also has SLSA build provenance, which GitHub stores as an
attestation. The release workflow verifies all of this before it finishes;
these steps repeat it on your machine.

## Download and verify

Set the version and your platform (`linux` or `darwin`, `amd64` or
`arm64`):

```sh
VERSION=v0.3.0
PLATFORM=darwin_arm64
gh release download "$VERSION" --repo Yelethe1st/aegis \
  --pattern "aegisctl_${VERSION#v}_${PLATFORM}.tar.gz" --pattern 'checksums.txt*'
```

Check that the checksums were signed by this repository's release
workflow for that tag, then that the archive matches them
([Cosign](https://docs.sigstore.dev/cosign/system_config/installation/)):

```sh
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/Yelethe1st/aegis/.github/workflows/ci.yaml@refs/tags/$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
shasum -a 256 --check --ignore-missing checksums.txt
```

Optionally, check where it was built:

```sh
gh attestation verify "aegisctl_${VERSION#v}_${PLATFORM}.tar.gz" --repo Yelethe1st/aegis
```

Then install it:

```sh
tar -xzf "aegisctl_${VERSION#v}_${PLATFORM}.tar.gz" aegisctl
sudo install -m 755 aegisctl /usr/local/bin/aegisctl
aegisctl --version
```

On Windows, download the `.zip`, verify it the same way, and put
`aegisctl.exe` on your `PATH`.

## Shell completion

```sh
aegisctl completion zsh > "${fpath[1]}/_aegisctl"   # or bash, fish, powershell
```

## From source

```sh
make build        # bin/aegisctl, versioned from git describe
make cli-snapshot # every release archive, unsigned, in .local/dist
```

The build is reproducible: it uses `-trimpath` and takes file times from
the commit, and two snapshot builds of the same commit gave identical
archives. A snapshot embeds its snapshot version rather than the tag, so
it does not reproduce a release's own checksums.
