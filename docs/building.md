# Building

Requirements:

- Go 1.26.0 or newer (verified with Go 1.26.8 on linux/amd64)

Commands:

```bash
gofmt -l .
go vet ./...
go test ./...
go list ./...
```

No code generation step is required. The only external Go module is `github.com/google/uuid`,
declared in `go.mod` and pinned in `go.sum`.

The GitHub Actions workflow `.github/workflows/go-verify.yml` performs formatting checks, vet,
build, and tests on pushes and pull requests.
