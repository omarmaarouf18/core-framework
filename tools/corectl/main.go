// Command corectl scaffolds code for core-framework.
//
//	corectl new service <name>    create services/<name> and wire it into compose and the gateway
//
// Run it from the repository root (the directory with go.work).
package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

//go:embed templates/*.tmpl
var templates embed.FS

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}[a-z0-9]$`)

// reserved names collide with the base services or with Go tooling.
var reserved = map[string]bool{"gateway": true, "auth": true, "notification": true, "internal": true, "vendor": true, "testdata": true}

func main() {
	if err := run(os.Args[1:], ".", os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "corectl:", err)
		os.Exit(1)
	}
}

func run(args []string, root string, out io.Writer) error {
	if len(args) == 3 && args[0] == "new" && args[1] == "service" {
		return newService(root, args[2], out)
	}
	return errors.New("usage: corectl new service <name>")
}

// Data feeds the templates.
type Data struct {
	Name   string // orders-api
	Ident  string // ordersApi
	Title  string // OrdersApi
	Topic  string // orders-api.events
	Module string
}

func newService(root, name string, out io.Writer) error {
	if !nameRe.MatchString(name) || strings.Contains(name, "--") {
		return fmt.Errorf("invalid name %q: use 3-32 lowercase letters, digits and single dashes, starting with a letter", name)
	}
	if reserved[name] {
		return fmt.Errorf("%q is reserved", name)
	}
	// All file access goes through an os.Root opened on the repository, so
	// nothing can be read or written outside it whatever a name or a symlink
	// inside says.
	repo, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer repo.Close()
	if _, err := repo.Stat("go.work"); err != nil {
		return errors.New("run corectl from the repository root (go.work not found)")
	}
	rel := filepath.Join("services", name)
	if _, err := repo.Stat(rel); err == nil {
		return fmt.Errorf("%s already exists", rel)
	}
	d := Data{Name: name, Ident: ident(name, false), Title: ident(name, true), Topic: name + ".events", Module: "github.com/omarmaarouf18/core-framework/services"}

	files := map[string]string{"main.go": "main.go.tmpl", "main_test.go": "main_test.go.tmpl"}
	rendered := map[string][]byte{}
	for dst, src := range files {
		t, err := template.ParseFS(templates, "templates/"+src)
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.Execute(&b, d); err != nil {
			return err
		}
		formatted, err := format.Source(b.Bytes())
		if err != nil {
			return fmt.Errorf("generated %s is not valid Go: %w", dst, err)
		}
		rendered[dst] = formatted
	}
	if err := repo.MkdirAll(rel, 0o750); err != nil {
		return err
	}
	for dst, b := range rendered {
		// Source files are meant to be read by other tools and users.
		if err := repo.WriteFile(filepath.Join(rel, dst), b, 0o644); err != nil { // #nosec G306 -- Go source in the repository
			return err
		}
	}
	fmt.Fprintf(out, "created %s/main.go and main_test.go\n", rel)

	if err := wireCompose(repo, filepath.Join("deploy", "docker-compose.yml"), d); err != nil {
		fmt.Fprintf(out, "compose not updated (%v); add the service by hand\n", err)
	} else {
		fmt.Fprintf(out, "added %s to deploy/docker-compose.yml and the gateway route /%s/\n", name, name)
	}
	fmt.Fprintf(out, "\nnext:\n  go test ./services/%s/...\n  docker compose -f deploy/docker-compose.yml --env-file deploy/.env up --build %s\n", name, name)
	return nil
}

// wireCompose inserts the service block at the "# corectl:services" marker
// and appends a gateway route.
func wireCompose(repo *os.Root, path string, d Data) error {
	b, err := repo.ReadFile(path)
	if err != nil {
		return err
	}
	s := string(b)
	const marker = "  # corectl:services"
	if !strings.Contains(s, marker) {
		return errors.New("marker '# corectl:services' not found")
	}
	if strings.Contains(s, "\n  "+d.Name+":\n") {
		return errors.New("service already in compose")
	}
	block := fmt.Sprintf("  %s:\n    <<: *service\n    build: { context: .., args: { PKG: services/%s } }\n\n%s", d.Name, d.Name, marker)
	s = strings.Replace(s, marker, block, 1)
	routeRe := regexp.MustCompile(`(?m)^(\s+ROUTES:\s*)(.*)$`)
	if routeRe.MatchString(s) {
		s = routeRe.ReplaceAllString(s, fmt.Sprintf("${1}${2},/%s/=http://%s:8080", d.Name, d.Name))
	}
	return repo.WriteFile(path, []byte(s), 0o644) // #nosec G306 -- compose file in the repository
}

func ident(name string, upper bool) string {
	parts := strings.Split(name, "-")
	for i, p := range parts {
		if i == 0 && !upper {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, "")
}
