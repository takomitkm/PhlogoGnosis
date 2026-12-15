# C ABI bridge

`cbindings/` builds a `package main` cgo wrapper as a C shared library:

```bash
CGO_ENABLED=1 go build -buildmode=c-shared -o libphlogognosis.so ./cbindings
```

Exported functions return NUL-terminated JSON strings. Call `phlogo_free_string` on every returned
pointer. The bridge is a thin, stateless helper over audited core packages; it does not start
network measurements or carry traffic.

See `docs/building.md` for release asset names and platform boundaries.
