# Builds

The [README's quickstart](../README.md) holds the command that builds the binary. The `replace` lines of go.mod name the directories of the three checkouts that a build and the check take beside this one.

`go run ./check` runs every check, and the doc comment of [`check/`](../check/main.go) states where to run it. The command checks the formatting, runs `go vet`, govulncheck, and the tests, and builds the server for arm64 and amd64. It vets and builds the binary of the [renewal test](tests.md#a-public-machine) too. It fails when the server compiles in a package outside the standard library and the modules that the check admits.
