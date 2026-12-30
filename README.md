# Rexy

[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

A self-hosted proxy router. One local endpoint for all your proxies.

Rexy sits between your apps and your upstream proxies, whether they come from a
provider or a plain list. Pick the upstream, country or session per request in
the proxy username, and manage credentials in one place.

```sh
curl -x http://country-us:x@127.0.0.1:8080 https://example.com
curl -x http://provider-decodo-country-de-sid-cart1:x@127.0.0.1:8080 https://example.com
curl -x socks5h://country-us:x@127.0.0.1:8080 https://example.com
```

## Features

- Works with any client that supports an HTTP or SOCKS5 proxy
- Target by country, region, city or ASN, with sticky sessions
- A new exit for a session on demand, by command or link
- Built-in support for Shifter and Decodo
- HTTP and SOCKS5 proxy lists with health checks and automatic failover
- System proxy setup for macOS, Windows and GNOME
- Optional traffic capture for debugging
- Runs on macOS, Linux and Windows with no dependencies

## Installation

On macOS and Linux:

```sh
curl -fsSL https://github.com/AwaludinAR/Rexy/releases/latest/download/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://github.com/AwaludinAR/Rexy/releases/latest/download/install.ps1 | iex
```

The script checks the download against its checksum and puts `rexy` in
`~/.local/bin`, in `/usr/local/bin` if you are root, or in
`%LOCALAPPDATA%\Programs\rexy` on Windows. `REXY_INSTALL_DIR` picks another
directory and `REXY_VERSION` another version.

To update later, run `rexy update`. `rexy update --check` only looks for a newer
version.

You can also download a binary from the
[releases page](https://github.com/AwaludinAR/Rexy/releases), or install with Go:

```sh
go install github.com/AwaludinAR/rexy/cmd/rexy@latest
```

### Docker

```sh
docker run --rm -it -v rexy:/data ghcr.io/awaludinar/rexy provider add
docker run -d --name rexy -v rexy:/data -p 127.0.0.1:8080:8080 ghcr.io/awaludinar/rexy
```

To set up the provider without a prompt, pass it in the
[environment](#configuration) and skip the first command. This one takes the
password from your shell's `REXY_PROVIDER_PASSWORD`:

```sh
docker run -d --name rexy -v rexy:/data -p 127.0.0.1:8080:8080 \
  -e REXY_PROVIDER_ADAPTER=decodo \
  -e REXY_PROVIDER_ACCOUNT=acme \
  -e REXY_PROVIDER_PASSWORD \
  ghcr.io/awaludinar/rexy
```

## Quick start

```sh
rexy provider add     # interactive setup
rexy provider test    # check the connection
rexy serve            # listen on 127.0.0.1:8080
```

### Run in the background

`rexy service` keeps the gateway running on macOS, and on Linux with systemd:

```sh
export REXY_GATEWAY_PASSWORD=...
rexy service install --listen 0.0.0.0:8080
rexy service status
rexy service restart    # after you change providers
rexy service uninstall
```

It runs as your own user and needs no root. On Linux it starts at boot, on macOS
when you log in. Run `install` again to change a setting; the others stay as they
are. `rexy update` restarts it.

## Usage

### Routing options

Options go in the proxy username as `key-value` pairs joined by hyphens. The
password can be anything unless you [set one](#configuration).

| Option | Example | Description |
| --- | --- | --- |
| `provider` | `provider-decodo` | Provider to use instead of the default |
| `country` | `country-us` | Two-letter country code, or several to pick from, as in `country-us_de_jp` |
| `region` | `region-california` | State or region |
| `city` | `city-new_york` | City, with underscores for spaces |
| `asn` | `asn-7922` | Network number |
| `os` | `os-windows` | Operating system of the exit device |
| `type` | `type-residential` | Network type |
| `sid` | `sid-cart1` | Session ID; requests with the same ID share an exit |
| `ttl` | `ttl-600` | Session lifetime in seconds |
| `strict` | `strict-true` | Fail instead of using a different exit |
| `label` | `label-laptop` | Name for the client, shown in captured traffic |

### Providers

```sh
rexy provider add decodo --adapter decodo
rexy provider list
rexy provider use decodo
```

| | `shifter` | `decodo` | `static` |
| --- | :---: | :---: | :---: |
| Country, city, ASN | ✓ | ✓ | ✓ |
| Region | ✓ | US only | ✓ |
| OS | ✓ | | |
| Network type | ✓ | residential | |
| Sticky sessions | up to 1 hour | up to 24 hours | while the proxy is up |

### Proxy lists

Use the `static` adapter for proxies you already have, or for public lists:

```sh
rexy provider add mylist --adapter static
rexy pool import mylist proxies.txt
rexy pool source add mylist https://example.com/socks5.txt --protocol socks5
rexy pool list mylist
```

Lists contain one proxy per line:

```
203.0.113.10:8080
203.0.113.11:8080:user:password
socks5://user:password@203.0.113.12:1080
```

While `rexy serve` is running, it refreshes lists added by URL and checks
proxies in the background. Run `rexy pool check mylist` to check all of them at
once.

> [!WARNING]
> The operator of a public proxy can read and modify unencrypted traffic. Don't
> send credentials over plain HTTP.

### Sessions

Requests with the same `sid` share an exit. Give each browser profile, account or
job its own `sid` to keep their exits apart, and set a `ttl`, because a provider's
default can be short:

```
country-us-sid-shop1-ttl-3600
country-us-sid-shop2-ttl-3600
```

With a list of countries, as in `country-us_de_jp-sid-shop1`, rexy picks one for
the session and keeps it until you rotate the session. Without a `sid`, it picks
one for each connection.

To give a session a new exit without changing its username:

```sh
rexy session rotate country-us-sid-shop1
```

Some browsers have a field for a link that changes a proxy's IP. This prints one
for the session:

```sh
rexy session link country-us-sid-shop1 --gateway https://proxy.example.com
```

For another session, copy the link and change `shop1` in it. The link does not
contain the gateway password and gives no access to the proxy, but anyone who has
it can rotate all sessions.

Both commands need a running gateway. Without `--gateway` they use the one of
`rexy service` with its password, or else `http://127.0.0.1:8080`. Rotating closes
the session's open connections. With a small proxy list, the new exit can be the
same one again.

#### Donut Browser

[Donut Browser](https://github.com/zhom/donutbrowser) needs one proxy per profile.
Add one with a username such as `country-us_de_jp-sid-shop1-ttl-3600`, and paste
the link of the session as its change IP link. For the next profile, use another
`sid` in both. For an `https://` gateway, choose the type `HTTP over TLS`.

Rexy can also do this for all profiles at once:

```sh
rexy session sync donut country-us --gateway https://proxy.example.com
```

Turn on the local API in Donut's settings first, and enter its token when Rexy
asks. Run the command again after you add profiles, or with another username to
change the proxies it made. `--profile "Shop 1"` limits it to one profile. Profiles
with a VPN or a proxy of your own are skipped.

#### Moltskin

[Moltskin](https://github.com/yushui2022/Moltskin-Browser) works the same way, with
the link as the refresh URL of the proxy:

```sh
rexy session sync moltskin country-us --gateway https://proxy.example.com
```

Moltskin must be open. Rexy reads its API token from Moltskin's data folder on
this computer, so you don't have to enter one. Moltskin refuses refresh URLs on
local and private addresses. With such a gateway each profile still gets its own
exit, and `rexy session rotate` changes it.

Moltskin does not reveal proxy passwords, so each sync writes the proxies of closed
profiles again. If Moltskin only opens profiles whose proxy passed its check, check
them again afterwards.

### Another Rexy

A Rexy on another machine can be a provider too. The endpoint is its URL, and the
password is the one its clients must send:

```sh
rexy provider add home --adapter rexy --endpoint https://proxy.example.com
curl -x http://provider-home-country-us:x@127.0.0.1:8080 https://example.com
```

It uses the default provider over there. To choose another one, name it with
`--account`. Which routing options work depends on that provider.

### System proxy

`rexy connect` points the computer's proxy settings at a provider and restores
them when you press Ctrl+C:

```sh
rexy connect country-us
```

To use [another Rexy](#another-rexy) without saving it as a provider, pass its
URL:

```sh
rexy connect country-us --gateway https://proxy.example.com
```

Local networks are reached directly, and `--bypass` adds more hosts. If macOS
requires an administrator password, `sudo` asks for it.

Sites can see where their name was looked up. If your provider does that far from
the exit, let Rexy do it through the exit instead. The first visit to each site
then takes longer:

```sh
rexy connect country-us --dns exit
```

`rexy serve` takes the same flag.

If Rexy was killed before it could restore the settings, run `rexy disconnect`.

> [!NOTE]
> Only programs that follow the system proxy are affected. Many terminal programs
> and games ignore it, and UDP is not proxied. WebRTC in a browser uses UDP, so a
> site can still learn your real address from it.

### Traffic capture

```sh
rexy serve --capture
rexy flows list --host example.com
rexy flows show 42
rexy flows clear --older-than 7d
```

`rexy service install --capture` does the same in the background, and deletes what
is older than 7 days. `--capture=30d` keeps it longer, and `--capture=off` stops it.

Plain HTTP is recorded in full, unless the client uses SOCKS5. HTTPS is not
decrypted; only connection metadata is recorded.

Run `rexy <command> --help` for all commands and flags.

## Configuration

| Variable | Description | Default |
| --- | --- | --- |
| `REXY_HOME` | Data directory | `~/.rexy` |
| `REXY_GATEWAY_PASSWORD` | Password clients must send, also used by `rexy connect --gateway` and `rexy session` | none |
| `REXY_DONUT_TOKEN` | Token of Donut's local API, for `rexy session sync donut` | none |
| `REXY_MOLTSKIN_TOKEN` | Token of Moltskin's API, for `rexy session sync moltskin` | read from Moltskin's data folder |
| `REXY_PROVIDER_ADAPTER` | Adapter of the provider that `rexy serve` saves as `main` | none |
| `REXY_PROVIDER_ACCOUNT` | Account of that provider | none |
| `REXY_PROVIDER_PASSWORD` | Password of that provider, also used by `rexy provider add` | none |
| `REXY_PROVIDER_ENDPOINT` | Endpoint of that provider, as `host:port` | set by the adapter |

When `REXY_PROVIDER_ADAPTER` is set, `rexy serve` saves the `main` provider each
time it starts, replacing changes made with `rexy provider add`. Other providers
stay as they are.

Provider credentials are stored unencrypted in the data directory.

## Contributing

Issues and pull requests are welcome. Run the tests before you submit a change:

```sh
go test ./...
```

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org).

## License

[MIT](LICENSE)
