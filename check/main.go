// Command check runs its checks from the repository's root, as root on a throwaway Fedora instance with the newest
// stable Go on PATH. The checks run as nobody on a copy of the repository.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	checkrunner "varuniyer.net/CheckRunner"
)

const renewalTestTag = "renewaltest"

// goForEachBuild runs the go subcommand for each of the architectures, with the tags of the server and then with the
// tag of the binary of docs/tests.md's renewal test.
func goForEachBuild(
	log io.Writer, repository string, architectures []string, subcommand string, arguments ...string,
) error {
	for _, architecture := range architectures {
		for _, tags := range []string{"", renewalTestTag} {
			err := checkrunner.Run(log, repository, []string{"GOARCH=" + architecture}, "go",
				append([]string{subcommand, "-tags", tags}, arguments...)...)
			if err != nil {
				return fmt.Errorf("for %s with the tags %q: %w", architecture, tags, err)
			}
		}
	}

	return nil
}

func main() {
	checkrunner.ExitOnFailure(func() error {
		if len(os.Args) == 3 && os.Args[1] == "-unprivileged" {
			repository := filepath.Join(os.Args[2], "repository")

			return checkrunner.InParallel([]checkrunner.Check{
				{Name: "static_checks", Body: func(log io.Writer) error {
					// StaticChecker vets the code for runtime.GOARCH without the tag renewaltest.
					err := checkrunner.Run(log, repository, nil, "go", "vet", "-tags", renewalTestTag, "./...")
					if err != nil {
						return fmt.Errorf("vet with the tag %s: %w", renewalTestTag, err)
					}

					err = goForEachBuild(log, repository, slices.DeleteFunc(checkrunner.Architectures(),
						func(architecture string) bool { return architecture == runtime.GOARCH }), "vet", "./...")
					if err != nil {
						return err
					}

					err = checkrunner.OutsideImports(
						log, repository, nil, []string{"varuniyer.net/DNSertify", "varuniyer.net/TOML-to-JSON"}, ".")
					if err != nil {
						return fmt.Errorf("check the imports: %w", err)
					}

					return checkrunner.Run(log, repository, nil, "go", "run", "golang.org/x/vuln/cmd/govulncheck@latest", "./...")
				}},
				{Name: "go test ./...", Body: func(log io.Writer) error {
					err := checkrunner.Run(log, repository, nil, "go", "test", "./...")
					if err != nil {
						return fmt.Errorf("run the tests: %w", err)
					}

					return nil
				}},
				{Name: "cross_builds", Body: func(log io.Writer) error {
					return goForEachBuild(log, repository, checkrunner.Architectures(), "build", "-o", os.DevNull, ".")
				}},
			})
		}
		// These directories repeat go.mod's replace lines. A mismatch stops the checks' build with an error,
		// so both places keep the literal.
		work, err := checkrunner.WorkDirectory(map[string]string{
			"repository": ".", "DNSertify": "../DNSertify", "TOML-to-JSON": "../TOML-to-JSON",
		})
		if work != "" {
			defer func() { _ = os.RemoveAll(work) }()
		}

		if err != nil {
			return fmt.Errorf("prepare the work directory: %w", err)
		}

		return checkrunner.RunUnprivileged(work, "-unprivileged", work)
	})
}
