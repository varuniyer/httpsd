module varuniyer.net/httpsd

go 1.27

require (
	golang.org/x/sys v0.51.0
	varuniyer.net/CheckRunner v0.0.0
	varuniyer.net/DNSertify v0.0.0
	varuniyer.net/TOML-to-JSON v0.0.0
)

replace varuniyer.net/DNSertify => ../DNSertify

replace varuniyer.net/CheckRunner => ../CheckRunner

replace varuniyer.net/TOML-to-JSON => ../TOML-to-JSON
