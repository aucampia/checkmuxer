## Install

Pin it in a project, with mise or as a Go tool:

```sh
mise use github:aucampia/checkmuxer@X.Y.Z
go get -tool github.com/aucampia/checkmuxer@vX.Y.Z
```

Install it for yourself, with mise or Go:

```sh
mise use -g github:aucampia/checkmuxer@X.Y.Z
go install github.com/aucampia/checkmuxer@vX.Y.Z
```

Install it in a GitHub Actions job:

```yaml
- uses: aucampia/checkmuxer@COMMIT_SHA # vX.Y.Z
```

Run it once, without installing it:

```sh
mise exec github:aucampia/checkmuxer@X.Y.Z -- checkmuxer --version
go run github.com/aucampia/checkmuxer@vX.Y.Z --version
```

<details>
<summary>Download and verify a binary</summary>

There are binaries for Linux and macOS, on amd64 and arm64. For Linux on amd64, in an empty directory:

```sh
gh release download vX.Y.Z -R aucampia/checkmuxer -p '*_linux_amd64.tar.gz'
gh attestation verify checkmuxer_X.Y.Z_linux_amd64.tar.gz --repo aucampia/checkmuxer &&
  tar -xzf checkmuxer_X.Y.Z_linux_amd64.tar.gz checkmuxer
```

</details>

More about each way: [installing checkmuxer](https://github.com/aucampia/checkmuxer/blob/vX.Y.Z/docs/installing.md).
