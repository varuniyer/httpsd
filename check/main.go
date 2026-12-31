// Command check runs every check of this repository, from its root, as root on a throwaway Fedora instance with the
// newest stable Go on PATH. The checks run as nobody on a copy of the repository.
package main

import (
	"io"
	"os"
	"path/filepath"

	gocichecks "Go-CI-checks"
)

// goForEachBuild runs the go subcommand for each architecture, with the tags of the server and then with the
// tag of the binary of docs/tests.md's renewal test.
func goForEachBuild(log io.Writer, repository, subcommand string, arguments ...string) error {
	for _, architecture := range gocichecks.Architectures {
		for _, tags := range []string{"", "renewaltest"} {
			if err := gocichecks.Run(log, repository, []string{"GOARCH=" + architecture}, "go", append([]string{subcommand, "-tags", tags}, arguments...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

func main() {
	gocichecks.ExitOnFailure(func() error {
		if len(os.Args) == 3 && os.Args[1] == "-unprivileged" {
			repository := filepath.Join(os.Args[2], "repository")
			return gocichecks.InParallel([]gocichecks.Check{
				{Name: "static_checks", Body: func(log io.Writer) error {
					if err := gocichecks.Gofmt(log, repository); err != nil {
						return err
					}
					if err := goForEachBuild(log, repository, "vet", "./..."); err != nil {
						return err
					}
					if err := gocichecks.OutsideImports(log, repository, nil, []string{"DNS-01-certificates", "TOML-to-JSON"}, "."); err != nil {
						return err
					}
					return gocichecks.Run(log, repository, nil, "go", "run", "golang.org/x/vuln/cmd/govulncheck@latest", "./...")
				}},
				{Name: "go test ./...", Body: func(log io.Writer) error { return gocichecks.Run(log, repository, nil, "go", "test", "./...") }},
				{Name: "cross_builds", Body: func(log io.Writer) error { return goForEachBuild(log, repository, "build", "-o", os.DevNull, ".") }},
			})
		}
		// These directories repeat go.mod's replace lines. A mismatch stops the checks' build with an error,
		// so both places keep the literal.
		work, err := gocichecks.WorkDirectory(map[string]string{"repository": ".", "DNS-01-certificates": "../DNS-01-certificates", "TOML-to-JSON": "../TOML-to-JSON"})
		if work != "" {
			defer os.RemoveAll(work)
		}
		if err != nil {
			return err
		}
		return gocichecks.RunUnprivileged(work, "-unprivileged", work)
	})
}
