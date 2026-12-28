# AG-UI 1.0 schema and fixtures

Copied unchanged from the AG-UI repository, github.com/ag-ui-protocol/ag-ui,
at commit 96caee88f5e441d4901d626b5d199a3e9de7c667 (spec/1.0 last changed in
a1a30759aeaf8de31488a81115d74e70af28afb9, 2026-11-04), under its MIT license
(LICENSE here):

- `schema.json` is `spec/1.0/schema.json`, the frozen 1.0 schema.
- `fixtures/<definition>/valid/` is every valid fixture of
  `spec/1.0/fixtures`. The invalid fixtures are left out: decoding does not
  validate values.

To update, copy the same paths from a newer commit, change the commit
above, and run `go test ./internal/run/agui`.
