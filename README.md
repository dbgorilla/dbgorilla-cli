# dbgorilla

[![test](https://github.com/dbgorilla/dbgorilla-cli/actions/workflows/test.yml/badge.svg)](https://github.com/dbgorilla/dbgorilla-cli/actions/workflows/test.yml)
[![lint](https://github.com/dbgorilla/dbgorilla-cli/actions/workflows/lint.yml/badge.svg)](https://github.com/dbgorilla/dbgorilla-cli/actions/workflows/lint.yml)
[![CodeQL](https://github.com/dbgorilla/dbgorilla-cli/actions/workflows/codeql.yml/badge.svg)](https://github.com/dbgorilla/dbgorilla-cli/actions/workflows/codeql.yml)
[![release](https://img.shields.io/github/v/release/dbgorilla/dbgorilla-cli?logo=github)](https://github.com/dbgorilla/dbgorilla-cli/releases/latest)
[![Go version](https://img.shields.io/github/go-mod/go-version/dbgorilla/dbgorilla-cli)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

The DBGorilla CLI. Sign in to a DBGorilla deployment and connect your IDE/agent (Claude Code, Cursor, VS Code, opencode, Gemini CLI, JetBrains IDEs) via MCP in three commands.

## Install

### Homebrew

```sh
brew trust dbgorilla/tap   # recent Homebrew requires trusting third-party taps once
brew install dbgorilla/tap/dbgorilla
dbgorilla login
```

On Homebrew versions without a `brew trust` command, skip that line.

Installs the `dbgorilla` binary with a `dbg` alias — use whichever you prefer.

`login` with no flags signs you in to the hosted deployment at `https://app.dbgorilla.com`, which is where the CLI points when nothing else is configured. For a self-hosted deployment, name it once:

```sh
dbgorilla --api-url https://<your-deployment> login
```

If you signed up with an email and a password rather than Google, GitHub or GitLab, sign in with your organization name, exactly as on the sign-up form (capitals included), and your email. The browser link `login` prints cannot sign in these accounts. Run this in your own terminal and type the password when asked:

```sh
dbgorilla login --organization "<organization name>" --account <email>
```

If a coding agent is setting DBGorilla up for you, have it give you this command to run rather than typing your password into the chat. Unattended scripts can send the password on standard input.

The first `dbgorilla login` persists the API URL (and `--insecure` if you pass it) to `~/.config/dbgorilla/cli.toml` (or `$XDG_CONFIG_HOME/dbgorilla/cli.toml`), so every subsequent command runs without flags. Installing from a self-hosted deployment's `install.sh` writes that file for you, so the URL is already set before you log in.

### Go install

```sh
go install github.com/dbgorilla/dbgorilla-cli/cmd/dbgorilla@latest
```

Produces the `dbgorilla` binary (symlink it to `dbg` yourself if you want the short name). Requires a release cut with the `cmd/dbgorilla` layout.

### Manual

Download a binary from the [Releases page](https://github.com/dbgorilla/dbgorilla-cli/releases) and put it on your `PATH`.

## Shell completion

Homebrew installs set up tab completion for bash/zsh/fish automatically — nothing to do.

For Go install / manual installs, generate it yourself:

```sh
# zsh, current shell only
source <(dbgorilla completion zsh)

# zsh, every new shell (macOS/Homebrew paths shown; see `dbgorilla completion zsh --help` for Linux/bash/fish)
dbgorilla completion zsh > $(brew --prefix)/share/zsh/site-functions/_dbgorilla
```

`dbgorilla completion --help` lists bash, zsh, fish, and powershell, each with shell-specific setup instructions.

## Quick start

```sh
dbgorilla login          # sign in (browser-based SSO or username/password)
dbgorilla setup-ide      # configure every detected MCP client (Claude Code, Cursor, VS Code, ...)
dbgorilla doctor         # verify everything works
```

That's it. Restart your IDE/agent and DBGorilla is wired up.

## Supported MCP clients

`dbgorilla setup-ide` auto-detects every supported client installed on your
machine and configures each one. Pass `--client <slug>` to target a
specific tool, or `--list-clients` to see what's supported and which are
detected.

| Client | Slug | Setup type | MCP config | Skill directory |
|---|---|---|---|---|
| Claude Code | `claude-code` | writer | Prefers `claude mcp add`; falls back to direct file write | `~/.claude/skills/` (user) or `.claude/skills/` (project) |
| Cursor | `cursor` | writer | `~/.cursor/mcp.json` (user) or `.cursor/mcp.json` (project) | `~/.cursor/skills/` or `.cursor/skills/` |
| VS Code | `vscode` | writer | `~/.copilot/mcp-config.json` (user), read by VS Code's Copilot CLI discovery | `~/.copilot/skills/` or `.github/skills/` |
| opencode | `opencode` | writer | `~/.config/opencode/opencode.json` (user) | `~/.config/opencode/skills/` or `.opencode/skills/` |
| Gemini CLI | `gemini` | writer | `~/.gemini/settings.json` (user) | `~/.gemini/skills/` or `.gemini/skills/` |
| JetBrains IDEs | `jetbrains` | writer | `~/.ai/mcp/mcp.json` (user) or `.ai/mcp/mcp.json` (project), read by AI Assistant in every JetBrains IDE | `~/.junie/skills/` or `.junie/skills/` (Junie) |
| Claude Desktop | `claude-desktop` | manual hint | Remote HTTP MCP requires Settings → Connectors UI flow | none (skills are added in the app's settings) |

Alongside the MCP entry, every writer client also gets a short `dbgorilla`
skill (a `SKILL.md` in the directory listed) that tells the agent to check
the live database through these tools before reasoning about it from the
source alone. The skill is the same file for every client; it is written to
each client's own directory so that it works whichever one you set up.
`--remove` takes it away again.

JetBrains IDEs (IntelliJ IDEA, PhpStorm, PyCharm, WebStorm, GoLand, DataGrip
and the rest) share one AI Assistant plugin, and it reads one MCP file per
user, so a single `dbg setup-ide --client jetbrains` covers every JetBrains
IDE on the machine. AI Assistant lists the server switched off: tick
dbgorilla under Settings > Tools > AI Assistant > Model Context Protocol (MCP)
and click Apply, once per IDE. This needs AI Assistant 2025.3 or later; the CLI warns
when it finds an older IDE and tells you to paste the entry through
Settings > Tools > AI Assistant > Model Context Protocol (MCP) instead. For
Junie to use the server from inside AI Chat, turn on "Pass custom MCP
servers" under Settings > Tools > AI Assistant > Agents.

Two things that look like bugs and are not:

- **Close the IDE's Settings window before running `setup-ide`.** An open
  Settings window holds its own copy of the MCP list, and clicking Apply or
  OK writes that copy back over the file, old key included.
- **"Expected status code 200 but was 405" means the key was rejected.**
  AI Assistant falls back to the older SSE transport whenever the server
  refuses a request, and DBGorilla does not serve SSE, so the error you see
  is the fallback failing rather than the real cause. Re-run
  `dbg setup-ide --client jetbrains`, then Reconnect in the MCP settings.

Useful flags:

```sh
dbg setup-ide --list-clients              # what's supported, what's detected
dbg setup-ide --client cursor             # target one
dbg setup-ide --client cursor,vscode      # target several
dbg setup-ide --scope project             # override the per-client default scope
dbg setup-ide --dry-run                   # show what would be written
dbg setup-ide --print-config --client X   # print the entry to paste manually (key left as a placeholder)
dbg setup-ide --print-key                 # print the MCP API key that goes in it
```

The merge is safe: existing MCP servers and unrelated config keys are
preserved, every write is preceded by a `<path>.backup.<timestamp>`, and
JSONC files (with `//` comments) are refused rather than overwritten.

## Commands

| Command | What it does |
|---|---|
| `dbg login` | Sign in. Auto-detects SSO vs. username/password. |
| `dbg logout` | Clear stored credentials. |
| `dbg whoami` | Show the signed-in user and organization. |
| `dbg setup-ide` | Mint an MCP API key and register DBGorilla in every detected MCP client. See [Supported MCP clients](#supported-mcp-clients). |
| `dbg doctor` | Verify auth, API reachability, MCP key, and per-client config. |
| `dbg config set <key> <value>` | Set `api-url`, `insecure`, `ca-cert` or `image-source` in user config. |
| `dbg config get <key>` | Show the resolved value and where it came from. |
| `dbg config unset <key>` | Clear a key from the user config. |
| `dbg version` | Print version info. |
| `dbg completion <shell>` | Print a tab-completion script. See [Shell completion](#shell-completion). |

## Collector on a host without internet access

A collector that runs in Docker (the default `--target`) takes its image from the deployment you are signed in to, when the deployment serves one, and otherwise from the public registry. A self-hosted deployment that serves the image needs nothing from the internet: `dbg collector install` downloads it from the deployment, loads it into Docker, and runs it by image ID. `dbg collector upgrade` does the same. `--image` still picks an image yourself.

`image-source` makes the choice explicit:

| Value | Where the image comes from |
| --- | --- |
| `auto` (default) | The deployment's image when it serves one, otherwise the public registry. |
| `deployment` | Only the deployment's image. If it isn't available, the install stops instead of reaching the internet. |
| `registry` | The newest release in the public registry. |

Pass it as `--image-source` for one run, or save it with `dbg config set image-source <value>`. Like `ca-cert`, a saved value applies only to the deployment saved with it. A self-hosted `install.sh` saves `deployment` when the deployment serves the collector image. `image-source` applies to Docker collectors only: AWS, GCP and Instaclustr collectors always pull from a registry.

## Collector on AWS

`dbg collector install --target aws` deploys the collector as a single Fargate task that monitors your RDS/Aurora databases. It runs entirely with **your own** AWS credentials — the CLI reuses whatever `aws sso login` / `AWS_PROFILE` already resolves, and nothing sensitive passes through DBGorilla.

```sh
dbg collector install --target aws                 # discover the database, deploy
dbg collector install --target aws --dry-run       # show the config + validate, deploy nothing
```

In an account that has never used ECS, the install first creates ECS's service-linked role (`AWSServiceRoleForECS`), which ECS needs before it can create the collector's cluster. That needs `iam:CreateServiceLinkedRole`; without it, the install stops before deploying anything and prints the one command an administrator runs instead (`aws iam create-service-linked-role --aws-service-name ecs.amazonaws.com`). A dry run only reports that the role is missing.

With IAM database authentication the collector never holds a database password, but Postgres still needs its user created and granted `rds_iam` once, by an admin. The install offers to run that grant for you (or `--run-grant` runs it without asking), signing in as the database's master user as RDS reports it; `--grant-user` picks a different admin. The connection verifies the server certificate against Amazon's RDS certificate authorities, which the CLI carries. If the grant can't run from where you are, the install says why and prints the SQL to run yourself. To retry just the grant later, use `dbg collector install --target aws --grant-only --db-instance-id <id>`: it runs only the grant and leaves an installed collector and its databases unchanged.

The collector runs in a security group of its own, `<stack>-egress`, with no inbound rules and outbound only to 443 and the database ports. The install adds one inbound rule to each database's security group that admits that group on the database port, and uninstall removes it. Pass `--security-group-id` to run the collector in a group you choose instead. For this, the install's credentials need `ec2:DescribeSubnets`, `ec2:DescribeSecurityGroups`, `ec2:DescribeSecurityGroupRules`, `ec2:CreateSecurityGroup`, `ec2:CreateTags`, `ec2:AuthorizeSecurityGroupEgress`, `ec2:RevokeSecurityGroupEgress`, `ec2:AuthorizeSecurityGroupIngress`, `ec2:RevokeSecurityGroupIngress` and `ec2:DeleteSecurityGroup`. If you manage the database's security groups with Terraform or CloudFormation, add the rule there too, or the next apply removes it.

### The CloudFormation template

The stack is defined by a template DBGorilla publishes, so you can read exactly what will be created before running anything:

- <https://dbgorilla-cfn-us-east-1.s3.us-east-1.amazonaws.com/collector/fargate/latest.yaml>

The template is versioned independently of the CLI — its version tracks its parameter contract, which changes far more rarely than `dbg` does. A given CLI build deploys one specific version (currently `.../collector/fargate/v1.0.yaml`), and a published version is never rewritten: a contract change means a new version, so an existing install's template can't shift under it.

This published copy is the only one — the CLI carries no template of its own, so the file you read at that URL is exactly the file your account deploys. If it can't be reached, the install stops and tells you to update rather than deploying anything else. `dbg` therefore needs HTTPS egress to `dbgorilla-cfn-us-east-1.s3.us-east-1.amazonaws.com`; if that isn't possible, host the template yourself and pass `--template-url`.

### Launching it yourself

The template takes no injected values, so you can deploy it from the console without the CLI:

1. Write a config — see [`examples/collector-aws.toml`](examples/collector-aws.toml) for every available option.
2. Encode it (stack parameters are single-line, so it's base64):

   ```sh
   dbg collector encode-config collector-aws.toml
   ```

3. Open the [quick-create link](https://console.aws.amazon.com/cloudformation/home#/stacks/quickcreate?templateURL=https://dbgorilla-cfn-us-east-1.s3.us-east-1.amazonaws.com/collector/fargate/latest.yaml&stackName=dbgorilla-collector), paste it into **CollectorConfig**, and fill in the identity DBGorilla minted for you.

Secrets never go in the config: reference them as `${DBG_SERVER_SECRET}` and `${DBG_DB_PASSWORD}` and supply the real values through the `ServerSecret` / `DbPassword` parameters, which the stack stores in Secrets Manager.

## Collector for NetApp Instaclustr

`dbg collector install --provider instaclustr --cluster-id <id>` monitors a NetApp Instaclustr managed PostgreSQL cluster. The database *source* is independent of where the collector runs — locally in Docker (the default `--target`), on AWS Fargate, or on Google Compute Engine.

```sh
dbg collector install --provider instaclustr --cluster-id <id>
dbg collector refresh-firewall     # re-allowlist after this machine's IP changes

# Or run it on Fargate behind a NAT gateway with an Elastic IP, so the
# firewall entry never goes stale (~USD 35–40/month for the NAT + Elastic IP, plus NAT data processing):
dbg collector install --provider instaclustr --cluster-id <id> --target aws \
  --subnets subnet-aaa --security-group-id sg-bbb \
  --vpc-id vpc-ccc --nat-subnet-cidr 10.0.200.0/28
```

On the AWS path the first `--subnets` entry must be a public subnet (it hosts the NAT gateway), the security group needs egress to 443 and 5432, and the stack's `EgressIP` output is the address the install allowlists. `--stable-egress=false` skips the NAT but then requires `--allow-ip` (an address you manage), since a plain Fargate task's public IP is ephemeral.

```sh
# Or on Google Compute Engine behind a Cloud NAT with a reserved static
# address (~USD 3-5/month plus NAT data processing):
dbg collector install --provider instaclustr --cluster-id <id> --target gcp \
  --deploy-service-account projects/PROJECT/serviceAccounts/EMAIL \
  --region us-central1 --network projects/PROJECT/global/networks/NAME \
  --nat-subnet-cidr 10.10.200.0/28
```

On the GCP path networking is explicit too (`--region`/`--network` — there is no Cloud SQL instance to discover them from). Under stable egress the template creates its own subnetwork routed through a Cloud NAT scoped to only that subnetwork, so it never collides with a NAT the VPC already has; the deployment's `egress_ip` output is the address the install allowlists. `--stable-egress=false` instead requires `--allow-ip` and a `--subnetwork` with its own internet egress.

The install discovers the cluster through the Instaclustr Cluster Management API, creates a read-only `dbgorilla_monitor` role (`pg_monitor` + `pg_read_all_data` — the cluster's default user can do this itself, no support ticket), adds this machine's public IP to the cluster's firewall allowlist, and starts the collector.

Two Instaclustr API keys with two fates (create both in the Instaclustr console under Account Settings → API Keys):

- a **provisioning key** does the setup from your machine — discovery, the firewall rule, the role — and is never stored;
- a **read-only provisioning key** is the only one the collector keeps, for node discovery.

Flags or env vars supply them: `--instaclustr-user`/`INSTACLUSTR_USERNAME`, `--instaclustr-api-key`/`INSTACLUSTR_PROVISIONING_API_KEY`, `--instaclustr-readonly-key`/`INSTACLUSTR_READONLY_API_KEY`.

An optional **third key** enables Instaclustr's platform host metrics (node CPU/memory/disk tiles and infra alarms): their dedicated low-privilege *Prometheus* key, via `--instaclustr-prometheus-key`/`INSTACLUSTR_PROMETHEUS_API_KEY`. It ships with the collector like the read-only key (`IC_PROMETHEUS_API_KEY` on every substrate). Key kinds are partitioned on their side — a provisioning key cannot scrape metrics — so this one really is separate. Omit it and platform metrics stay off; database telemetry is unaffected. See [`examples/collector-instaclustr.toml`](examples/collector-instaclustr.toml) for the config the install renders.

The firewall allows *IP addresses*, so the collector host wants a stable public IP; when it changes anyway, `dbg collector refresh-firewall` re-allowlists the current one and retires the stale rule the CLI created (never one it didn't).
## Collector on Google Cloud

`dbg collector install --target gcp` deploys the collector as a single Compute Engine instance (a one-instance regional managed instance group on Container-Optimized OS) that monitors your Cloud SQL (PostgreSQL, MySQL) or AlloyDB databases. It runs entirely with **your own** Google Cloud credentials — the CLI reuses Application Default Credentials (`gcloud auth application-default login`, or `GOOGLE_APPLICATION_CREDENTIALS`), and nothing sensitive passes through DBGorilla.

```sh
dbg collector install --target gcp --deploy-service-account projects/PROJECT/serviceAccounts/EMAIL   # discover the database, deploy
dbg collector install --target gcp --dry-run                                                        # show the config + probe the template, deploy nothing
```

Infrastructure Manager actuates the deployment as the service account named by `--deploy-service-account`; it needs `roles/config.agent` plus permission to create the collector's instance group, service account and secrets. The project comes from `--project`, the credentials, `GOOGLE_CLOUD_PROJECT`, or gcloud's active configuration, in that order.

The collector instance joins the database's VPC (or `--network`) with a private IP only. Two things follow:

- **The VPC needs egress to the internet** — Cloud NAT, or an equivalent route — for the container image pull and the collector's connection to DBGorilla. Without it the deployment reports ACTIVE while the collector never starts; `dbg collector status` shows whether it connected.
- On a custom-mode VPC the instance needs a subnetwork in the database's region. The install picks it when the VPC has exactly one there; otherwise pass `--subnetwork`.

The template creates the collector's own service account, which under IAM database authentication is also the database user: the install prints the `gcloud … users create` and `GRANT` steps to run afterwards. Pass `--db-password` to use password authentication instead. With several databases in the project, an interactive run offers a picker; otherwise pass `--db-instance-id` (a Cloud SQL instance, or an AlloyDB `cluster` or `cluster/instance`).

### The Terraform template

The deployment is defined by the Terraform template in [`internal/collector/terraform/collector-gce/`](internal/collector/terraform/collector-gce/), which the CLI expects at `gs://dbgorilla-collector-templates/collector/gce/v1.4/`. It is versioned like the CloudFormation template: independently of the CLI, by its input-variable contract, and a published version is never rewritten. The CLI carries no copy of its own — it deploys the directory at that address, or one you host yourself via `--template-source gs://…` — and if the address cannot be reached the install stops before creating anything. Secrets never land in instance metadata or in the deployment inputs: the CLI writes them to Secret Manager itself, and the instance fetches them at boot with its own service account.

Not yet available for the gcp target: changing the monitored databases in place, and `dbg collector upgrade`. Both are `dbg collector uninstall` followed by a fresh install for now.


## Centralized Claude allowlist

If your org uses a managed Claude allowlist (Team / Enterprise tier on app.claude.com), `dbg setup-ide` may be blocked by policy. Run:

```sh
dbg setup-ide --print-admin-allowlist
```

...and send the output to whoever manages your Claude admin console. Once they allowlist `dbg`, re-run `dbg setup-ide`.

## Configuration

Two persisted settings: `api-url` and `insecure`. Both follow the same priority chain (highest first):

1. Command-line flag (`--api-url`, `--insecure` / `--insecure=false`)
2. Environment variable (`DBGORILLA_API_URL`; there is no `DBGORILLA_INSECURE` env var — persist via `dbg config set insecure true` or pass `--insecure` on each call)
3. `$XDG_CONFIG_HOME/dbgorilla/cli.toml` (per-user; defaults to `~/.config/dbgorilla/cli.toml`; written by `dbg login` and `dbg config set`)
4. `/etc/dbgorilla/cli.toml` (or `/Library/Application Support/dbgorilla/cli.toml` on macOS, `C:\ProgramData\dbgorilla\cli.toml` on Windows) — IT-deployed via MDM, read-only from the CLI
5. Built-in default: `https://app.dbgorilla.com`, the hosted deployment. `insecure` has no built-in default and stays off.

`api-url` therefore never comes up empty. A Homebrew install can't know a deployment URL, so with nothing configured the CLI targets the hosted product rather than refusing to run. Every layer above outranks it — including the user config file that a self-hosted `install.sh` writes at install time.

If you self-host and installed some other way (`go install`, a downloaded binary, a build from source), set the URL before you log in, or you'll be signing in to the hosted deployment instead of your own:

```sh
dbg config set api-url https://<your-deployment>
```

`dbg config get <key>` shows which layer won the lookup — `source: default` means the built-in above is in use. `dbg doctor` reports the same thing.

### A private certificate authority

A deployment whose certificate comes from an authority your machine does not trust needs that authority's PEM file. Give it to the CLI once, and verification stays on:

```sh
dbg config set ca-cert /path/to/ca.pem
```

`DBGORILLA_CA_CERT` sets it for one shell instead. Like `insecure`, a saved `ca-cert` applies only to the deployment saved with it. The CLI trusts it alongside the system's authorities, and a collector it installs trusts it too, so `--ca-cert` on `dbg collector install` is needed only to give the collector a different file. With neither set, a collector installed on Linux for a self-hosted deployment trusts the host's system CA bundle, so an authority already installed on the host is enough.

A self-hosted `install.sh` takes the same file and saves it for you:

```sh
curl -fsSL --cacert ca.pem https://<your-deployment>/install.sh | DBGORILLA_CA_CERT=ca.pem bash
```

### Persisted on successful login

`dbg login` writes both `api-url` (always) and `insecure` (when `--insecure` was explicitly passed) into the user config. This is the "I logged in once with the flags, now everything just works" pattern. Saved values are visible in `~/.config/dbgorilla/cli.toml`.

### Overriding persisted state

- `--api-url https://other` — one-shot override; doesn't change config.
- `--insecure=false` on `dbg login` — turns off any persisted `insecure = true`.
- `dbg config unset insecure` — clears `insecure` without re-logging in.
- `dbg config unset api-url` — clears the saved URL and falls back to the built-in default.

## Compatibility

Requires a DBGorilla deployment that exposes the Keycloak device-flow auth-config endpoint and the MCP API-key endpoints. If you're unsure whether your deployment qualifies, contact your DBGorilla administrator.

## Building from source

For contributors:

```sh
git clone https://github.com/dbgorilla/dbgorilla-cli.git
cd dbgorilla-cli
go build -o dbgorilla ./cmd/dbgorilla
```

Requires the Go version declared in `go.mod` (see the badge at the top of this README for the live value). Released binaries are produced from this same source by goreleaser on every `v*.*.*` tag — the `./dbgorilla` you build locally behaves identically.

Cross-compile for another platform:

```sh
GOOS=darwin GOARCH=arm64 go build -o dbg-darwin-arm64 ./cmd/dbgorilla
GOOS=darwin GOARCH=amd64 go build -o dbg-darwin-amd64 ./cmd/dbgorilla
GOOS=linux  GOARCH=amd64 go build -o dbg-linux-amd64 ./cmd/dbgorilla
GOOS=linux  GOARCH=arm64 go build -o dbg-linux-arm64 ./cmd/dbgorilla
```

## Feedback

Open an [issue](https://github.com/dbgorilla/dbgorilla-cli/issues/new/choose) for bug reports or feature requests. Please include the output of `dbg doctor` (redacting any sensitive values) and your platform.

## License

MIT
