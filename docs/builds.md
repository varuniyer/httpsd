# Builds

The [README's quickstart](../README.md) holds the command that builds the binary. The `replace` lines of go.mod name the directories of the three checkouts that a build and the check take beside this one.

`go run ./check` runs its checks, and the doc comment of [`check/`](../check/main.go) states where to run it. The command runs govulncheck and the tests, and builds the server for arm64 and amd64. It builds the binary of the [renewal test](tests.md#a-public-machine) too. It fails when the server compiles in a package outside the standard library and the modules that the check admits. The CI of [KMSign](https://github.com/varuniyer/KMSign) runs my StaticChecker on this repository before the check command, on the same instance. StaticChecker checks the formatting and vets the server for that instance's architecture. The check command vets the server for each of arm64 and amd64 that differs from that architecture, and the renewal test's binary for both.
