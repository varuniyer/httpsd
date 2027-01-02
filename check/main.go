// Command check runs every check of this repository, from its root, as root on a throwaway Fedora instance with the
// newest stable Go on PATH. The checks run as nobody on a copy of the repository.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	gochecker "varuniyer.net/GoChecker"
)

// goForEachBuild runs the go subcommand for each architecture, with the tags of the server and then with the
// tag of the binary of docs/tests.md's renewal test.
func goForEachBuild(log io.Writer, repository, subcommand string, arguments ...string) error {
	for _, architecture := range gochecker.Architectures {
		for _, tags := range []string{"", "renewaltest"} {
			err := gochecker.Run(log, repository, []string{"GOARCH=" + architecture}, "go",
				append([]string{subcommand, "-tags", tags}, arguments...)...)
			if err != nil {
				return fmt.Errorf("for %s with the tags %q: %w", architecture, tags, err)
			}
		}
	}

	return nil
}

func main() {
	gochecker.ExitOnFailure(func() error {
		if len(os.Args) == 3 && os.Args[1] == "-unprivileged" {
			repository := filepath.Join(os.Args[2], "repository")

			return gochecker.InParallel([]gochecker.Check{
				{Name: "static_checks", Body: func(log io.Writer) error {
					err := gochecker.Gofmt(log, repository)
					if err != nil {
						return fmt.Errorf("check the formatting: %w", err)
					}

					err = goForEachBuild(log, repository, "vet", "./...")
					if err != nil {
						return err
					}

					err = gochecker.OutsideImports(
						log, repository, nil, []string{"varuniyer.net/DNSertify", "varuniyer.net/TOML-to-JSON"}, ".")
					if err != nil {
						return fmt.Errorf("check the imports: %w", err)
					}

					return gochecker.Run(log, repository, nil, "go", "run", "golang.org/x/vuln/cmd/govulncheck@latest", "./...")
				}},
				{Name: "go test ./...", Body: func(log io.Writer) error {
					err := gochecker.Run(log, repository, nil, "go", "test", "./...")
					if err != nil {
						return fmt.Errorf("run the tests: %w", err)
					}

					return nil
				}},
				{Name: "cross_builds", Body: func(log io.Writer) error {
					return goForEachBuild(log, repository, "build", "-o", os.DevNull, ".")
				}},
			})
		}
		// These directories repeat go.mod's replace lines. A mismatch stops the checks' build with an error,
		// so both places keep the literal.
		work, err := gochecker.WorkDirectory(map[string]string{
			"repository": ".", "DNSertify": "../DNSertify", "TOML-to-JSON": "../TOML-to-JSON",
		})
		if work != "" {
			defer func() { _ = os.RemoveAll(work) }()
		}

		if err != nil {
			return fmt.Errorf("prepare the work directory: %w", err)
		}

		return gochecker.RunUnprivileged(work, "-unprivileged", work)
	})
}
