# Security policy

Report vulnerabilities privately through GitHub's private vulnerability reporting (Security tab →
"Report a vulnerability"), not in a public issue. Include steps to reproduce and the version or commit.

The security model (trust boundaries, fail-closed rules, token lifecycle, transport policy) is in
[docs/SECURITY.md](docs/SECURITY.md).

Supply chain: Go modules are pinned by `go.sum`; gate tools by `tools/versions.env`; GitHub Actions by
full commit SHA. CI runs gosec, govulncheck and gitleaks on every push; images carry build provenance.
