# Changelog

## Unreleased

### Changed

- The CLI's sign-in hints for an email-and-password account (next to the
  browser link, and the error when there is no terminal), the README and the
  installed skill now give one command,
  `dbgorilla login --organization "<organization name>" --account <email>`, to
  run in your own terminal and type the password there. When the organization
  and account were already given, the error fills them in. The CLI no longer
  suggests piping the password, which invited coding agents to ask for it in
  chat. Piping still works for unattended scripts.
- The installed skill tells coding agents to hand that command to the user
  rather than run it themselves.

## v0.9.3

### Added

- `dbg config set ca-cert <file>` trusts a deployment whose certificate comes
  from a private certificate authority, with verification left on. The CLI
  and any collector it installs both use it. `DBGORILLA_CA_CERT` sets it for
  one shell, and `install.sh` saves it when given the same variable.
- `dbg collector install` and `dbg collector upgrade` on Docker use the
  collector image the deployment serves, when it serves one, so a host with no
  route to the public registry can run a collector.
- `--image-source` and `dbg config set image-source` pick where a Docker
  collector's image comes from: `auto`, `deployment` (never the internet) or
  `registry`. A self-hosted `install.sh` saves `deployment` when the
  deployment serves the collector image.

### Changed

- On Linux, a collector installed for a self-hosted deployment with no
  `ca-cert` set now trusts the host's system CA bundle instead of the
  collector image's built-in one, so a certificate authority already installed
  on the host works without either. An existing collector keeps its trust
  until it is reinstalled.

### Dependencies

- Go modules and GitHub Actions bumped to current versions.

## v0.9.2

### Changed

- `dbgorilla login` in a terminal now asks "How did you sign up?" and lists
  both ways, instead of a yes/no question whose default opened the browser
  link. The browser link only signs in Google, GitHub and GitLab accounts.
- Without a terminal, the browser-link message now shows the exact command for
  an email-and-password account.
- The organization prompt, flag help and errors say the name must match the
  sign-up form with the same capitals. The README shows how to sign in a
  password account from a script, with the password on standard input.
- The installed DBGorilla skill tells coding agents to ask how the user signed
  up before running `dbgorilla login`.

## v0.9.1

### Added

- `dbgorilla login` supports accounts created with an email and password,
  alongside Google, GitHub and GitLab sign-in. In a terminal it asks how you
  signed up; `--organization` or `--account` picks password sign-in without
  asking.

- The DBGorilla skill that `dbg setup-ide` installs now also covers a
  project that needs a new PostgreSQL database: the agent asks you first,
  then creates one DBGorilla hosts and puts its connection string where the
  project reads config. Re-run `dbg setup-ide` after upgrading to get it.

- `dbg collector install --target aws --grant-only` runs only the one-time
  database grant, on the databases you name with `--db-instance-id` or
  `--config`, and leaves an installed collector and its stack alone. A failed
  grant now tells you to retry with it.

### Changed

- Password sign-in asks for "Organization name (as on the sign-up form)" and
  "Username or email", in place of "Tenant" and "Account". `--organization`
  replaces `--tenant`, which still works.

- `dbg collector install --target aws` now runs an RDS or Aurora collector in
  a security group of its own, with no inbound rules and outbound only to 443
  and the database ports, instead of in the database's group, which often
  admits the whole VPC. The install adds one inbound rule to each database's
  security group that admits the collector's group, and uninstall removes it.
  `--security-group-id` still runs the collector in the group you name.
  Existing installs keep the group they run in.

  The install's credentials now also need `ec2:CreateSecurityGroup`,
  `ec2:CreateTags`, `ec2:AuthorizeSecurityGroupEgress`,
  `ec2:RevokeSecurityGroupEgress`, `ec2:AuthorizeSecurityGroupIngress`,
  `ec2:RevokeSecurityGroupIngress`, `ec2:DescribeSecurityGroupRules`,
  `ec2:DescribeSubnets` and `ec2:DeleteSecurityGroup`.

- AWS uninstall waits for the stack to finish deleting, then removes the
  collector's security group. If the group is still in use, uninstall keeps a
  record of it and the next `dbg collector uninstall` finishes the job; a new
  install is refused until then.

- The one-time database grant on AWS now signs in as the database's master
  user as RDS reports it (`--grant-user` picks another admin), asks for the
  password once per database (a blank answer reuses an earlier one), and
  verifies the server certificate against Amazon's RDS certificate
  authorities, which the CLI now carries. For a region outside that bundle,
  set `PGSSLROOTCERT`. Each kind of failure is named, with the SQL to run
  yourself.

- On an AWS account that has never used ECS, the install now creates ECS's
  service-linked role first, which needs `iam:CreateServiceLinkedRole` once
  per account. Without that permission the install stops before deploying
  anything and prints the command an administrator runs.

- `dbg setup-ide --client vscode` now writes `~/.copilot/mcp-config.json`
  (or `$COPILOT_HOME/mcp-config.json`) under `mcpServers`, which VS Code
  reads through its GitHub Copilot CLI discovery, on by default. VS Code's
  add-server flow labels its own `mcp.json` files deprecated. VS Code now has
  one scope, user; `--scope project` writes the same file.

  If an older entry is still in `.vscode/mcp.json` or the user-profile
  `mcp.json`, or 0.9.0 left the skill in the project's
  `.github/skills/dbgorilla/`, `setup-ide` names it so you can remove it;
  VS Code would otherwise list DBGorilla twice. `setup-ide --remove` cleans
  all of them, and asks for a hand edit when a file has comments.

### Fixed

- A failed sign-in says what to fix: an email address that isn't verified
  yet, an unknown organization, or wrong credentials.

- Password sign-in accepts piped answers. Before, the password read failed
  with `Error: EOF`. When there is nothing to read, it says to run the command
  in a terminal.

- `dbg collector install --target docker` pointed at a database that is not
  PostgreSQL no longer blames PostgreSQL. A server that replies with bytes
  PostgreSQL never sends stops the install before provisioning anything
  (`--force` carries on). A server that closes the connection without a
  reply, as Cassandra on port 9042 does, gets a warning that it is either not
  PostgreSQL or a proxy or port-forward that could not reach the database,
  and a "Continue anyway?" prompt (`--yes` or `--force` carries on). Both
  messages say how to connect other databases. Before, the install reported
  the database as reachable and then failed with a PostgreSQL error
  ("unexpected EOF") that named the wrong cause.

- The first AWS install into an account that has never used ECS no longer
  fails partway with "Unable to assume the service linked role".

## v0.9.0

### Added

- `dbg setup-ide` now installs the DBGorilla skill for every client that
  reads one. Before, only Claude Code got it. Cursor, VS Code, opencode and
  Gemini CLI each had the MCP tools connected but nothing telling the agent
  when to use them, so on a database question they went on reasoning from
  the source alone.

  Each client gets its own copy in the directory it reads skills from:

  | Client | User scope | Project scope |
  |---|---|---|
  | Cursor | `~/.cursor/skills/` | `.cursor/skills/` |
  | VS Code | `~/.copilot/skills/` | `.github/skills/` |
  | opencode | `~/.config/opencode/skills/` | `.opencode/skills/` |
  | Gemini CLI | `~/.gemini/skills/` | `.gemini/skills/` |

  The skill is one short file, the same for every client. Re-running
  `setup-ide` leaves an up-to-date copy alone, and `setup-ide --remove`
  deletes it along with the MCP entry. An agent already running needs a
  restart, or its reload command, before it sees the new skill.

  Claude Desktop is unchanged. It takes skills through its own settings, not
  from a directory, so it still gets the manual hint only.

- `dbg setup-ide --dry-run` now names the skill it would install on every
  path. Before, it said so only when `claude mcp add` was going to be used.

- `dbg setup-ide` now sets up JetBrains IDEs. IntelliJ IDEA, PhpStorm,
  PyCharm, WebStorm, GoLand, DataGrip and the other JetBrains products share
  one AI Assistant plugin, and it reads its MCP servers from one file per
  user, `~/.ai/mcp/mcp.json`, or `.ai/mcp/mcp.json` in a project. The new
  `jetbrains` client writes the DBGorilla entry there, so one run covers
  every JetBrains IDE on the machine, and puts the skill in
  `~/.junie/skills/` (or `.junie/skills/`) where Junie reads it.

  AI Assistant lists the new server switched off. Tick `dbgorilla` under
  Settings > Tools > AI Assistant > Model Context Protocol (MCP) and click
  Apply, once in each IDE. The CLI prints this step after writing the file.

  This needs AI Assistant 2025.3 or later. The CLI warns when it finds an
  older IDE and tells you to paste the entry through the settings dialog.
  `setup-ide --remove --client jetbrains` undoes both.

### Changed

- `dbg setup-ide --print-config` no longer puts your MCP API key in its
  output. The entry now carries `YOUR_MCP_API_KEY` where the key goes, and
  the command says to get the key from `dbg setup-ide --print-key`. Its
  output is the thing people paste into chats, tickets and screenshots, and
  a credential should not ride along. If you script `--print-config` to
  write a config file, substitute the output of `--print-key` for the
  placeholder.

### Fixed

- `dbg doctor` now finds a client's DBGorilla entry at any scope that client
  supports, not only its default one. Before, `dbg setup-ide --client vscode
  --scope user` worked but `doctor` reported VS Code as not configured,
  because it only looked in the project's `.vscode/mcp.json`. When the entry
  is missing everywhere, `doctor` still names the default file.

### Dependencies

- Go modules and GitHub Actions bumped to current versions.

## v0.8.1

### Changed

- `dbg logout` no longer revokes the MCP API key. There is one key per user
  and every editor on every machine shares it, so signing out of one laptop
  stopped every editor everywhere until `setup-ide` was re-run on each. Logout
  is now local, like `gh auth logout`: it clears this machine's stored login
  and leaves the key alone. Revoking stays deliberate: `dbg logout
  --revoke-key`, `dbg setup-ide --rotate-key`, or the profile page.

### Fixed

- The stored login is now bound to the deployment it was issued for. Before,
  `dbg <command> --api-url https://other.example` sent the saved access
  token to that host, and a persisted `insecure = true` turned off
  certificate checks for it too. The CLI now refuses with "signed in to X,
  not Y. Run: dbg login --api-url Y", and `insecure` applies only to the host
  it was accepted for. A login saved by an earlier version carries no host
  and keeps working until the next `dbg login` records one.

## v0.8.0

### Added

- A `--fast-fork` collector installed inside an Instaclustr cluster's own VPC
  now admits itself on every fork by its security group: the install writes
  the collector's group into `allow_security_groups` when the collector dials
  private addresses. Fast forks were previously unavailable on that install,
  because its task address changes on every redeploy and there was no address
  to allowlist. If the cluster refuses the group and the install falls back to
  subnet rules, the key is left out, since a fork would refuse it too. Needs
  collector 0.12.1 or later, the first to understand `allow_security_groups`;
  an older collector ignores the key.

### Changed

- **`dbg collector install` and `dbg collector upgrade` now install the newest
  collector release.** With no `--image`, the CLI asks the public collector
  registry for its highest release version (a plain `X.Y.Z` tag; pre-releases
  and moving tags such as `latest` are skipped) and deploys that exact
  version, pinned to its image digest on every target (Docker, AWS Fargate,
  GCP, Instaclustr). The install prints the choice, for example
  `(collector 0.12.1, latest release)`.

  Before, the version came from the DBGorilla deployment's suggested version,
  or failing that from the `latest` tag. The deployment's suggestion is no
  longer used to choose an image. `--image` still overrides everything.

  If the registry cannot be reached, the install stops and tells you to pass
  `--image <repo>:<version>`, before any collector identity or cloud resource
  is created. It never falls back to a moving tag, because a collector deployed from one can change
  version when it restarts.

- **New databases get `explain` and `collect_statistics`, on every install
  path.** With no command flag, local Docker, `--target aws`, `--target gcp`,
  Instaclustr and `helm-values` installs now allow those two and nothing
  else. `explain` lets DBGorilla fetch the real execution plan for a slow
  query: the plan only, the query never runs. `collect_statistics` copies the
  optimizer's statistics, never table rows, so a recommendation can be tested
  on a replay of your planner before you see it. Without it the test cannot
  run and recommendations go out unchecked. `execute_query` stays off until
  you turn it on.

  Before, AWS and GCP allowed every command by default, so a scripted install
  turned them all on. Local Docker, `helm-values` and Instaclustr allowed
  none. **Scripted installs now get `explain` and `collect_statistics`** on
  every path.

  What to do:
  - To keep every command, add `--enable-commands`. It also allows read-only
    checks (`execute_query`), which run in a read-only transaction that is
    always rolled back, with a 30-second limit and at most 1,000 rows.
  - To pick a subset, use `--commands=explain` or
    `--commands=execute_query,explain`.
  - To allow nothing, use `--enable-commands=false` or `--commands=`.
    `helm-values` takes `--enable-commands=false`.

  An interactive AWS or GCP install still asks per database, now with
  `explain` and `collect_statistics` ticked and `execute_query` unticked.
  Unticking everything allows nothing.

  Existing collectors are not changed. Re-running `dbg collector install`
  against one you already have keeps each database's current commands unless
  you pass `--enable-commands` or `--commands`. A database added on that run
  gets the new default, as on a fresh install.

  `collect_statistics` needs collector 0.5.0 or later. A collector reads its
  config with a closed list of command names, so an older image refuses the
  whole config rather than the one command. When the install can tell from
  the image tag that the image is too old, it warns and names the ways out:
  a newer `--image`, or `--commands=explain`. A tag that is not a version
  (`latest`, a digest, a custom build) gets no warning.

  On MySQL, `collect_statistics` reads InnoDB's persistent optimizer
  statistics, so the monitoring user needs `SELECT` on
  `mysql.innodb_table_stats` and `mysql.innodb_index_stats`. The help text
  says so, and the grant guidance a GCP MySQL install prints includes them.

- MySQL databases on `--target gcp` can now be granted commands, and get the
  same default as Postgres. Before, the CLI gave a MySQL database none,
  whatever the flags said.

- `--enable-commands` now also allows `collect_statistics` on AWS and GCP
  collectors. Helm installs with `--enable-commands` already allowed it.

- Every `collector.toml` the CLI writes now carries a comment above
  `[commands]`. It says why `explain` and `collect_statistics` are on by
  default (plans only, never your queries; statistics only, never table
  rows, so recommendations can be tested), how to turn either off, and links
  the configuration reference. On AWS the config travels in a stack parameter
  capped at 4,096 bytes. When a config would not fit with its comments, the
  CLI drops the comments rather than refuse, so the comment never lowers how
  many databases one collector can watch.

### Fixed

- On the AWS Fargate `--fast-fork` install, the deployed config keeps the
  Provisioning API key, the fork commands and `allow_networks`. A plain
  component used to replace the fast-fork one partway through the install.

- `dbg collector install --target aws` and `dbg collector status` work with a
  profile that assumes a role from an `aws login` profile (`role_arn` with a
  `source_profile` holding `login_session`). The AWS SDK this tool uses
  rejects that chain — "failed to load assume role …, <nil>" — though it reads
  an `aws login` profile used on its own, and the `aws` CLI accepts both; the
  CLI now resolves the source's login credentials and assumes the role itself.
  A chain it cannot resolve that way (an `mfa_serial` role, or more than one
  link) keeps the SDK's error and prints the workaround: export the
  credentials with `aws configure export-credentials --format env`.

- A GCP MySQL install with IAM auth printed Postgres grant SQL
  (`GRANT pg_monitor ...`) as its final step. It now prints MySQL grants.
- On an AWS or GCP collector watching several databases, a database you left
  with no commands could still run every command when another database had
  commands turned on. Each database now gets only what was chosen for it.
  Re-running `dbg collector install` on an affected collector applies the
  fix, which turns commands off for that database.
- Unticking every command in the interactive checklist, or a `--commands`
  value that names no command (such as `,`), allowed every command instead of
  none. Both now mean none.
- The checklist described `explain` as running `EXPLAIN ANALYZE`. It never
  does: the collector requests the plan only, so the query is never executed.

## v0.7.0

This release publishes collector templates Fargate v1.4 and GCE v1.5; v0.6.0
shipped v1.2 and v1.3. Fargate v1.3 and GCE v1.4 were never published on their
own, so the changes the entries below attribute to them arrive in v1.4 and v1.5.

### Added

- `--fast-fork` and `--fast-fork-key` (or `INSTACLUSTR_FAST_FORK_KEY`): opt-in
  fast-fork sandbox support for Instaclustr collectors. When enabled, the
  collector carries a Provisioning API key (`IC_PROVISIONING_API_KEY`) and the
  full fork command set (fork_preflight through fork_delete), delivered on
  every deploy substrate (docker env-file; Fargate template v1.4's fifth
  `NoEcho` parameter and Secrets Manager secret; GCE template v1.5's fifth
  Secret Manager secret). The Fargate template's TaskRole also gains five
  read-only AWS IAM actions (ec2:DescribeAddresses, ec2:DescribeVpcs,
  fsx:DescribeFileSystems, fsx:DescribeVolumes,
  servicequotas:GetServiceQuota) for the fork preflight check. Without
  `--fast-fork` no Provisioning key is stored and the collector offers no
  fork commands; the five IAM actions are granted either way.

- `--instaclustr-prometheus-key` (or `INSTACLUSTR_PROMETHEUS_API_KEY`): the
  optional third Instaclustr key kind — their dedicated low-privilege
  Prometheus key — delivered to the collector as `IC_PROMETHEUS_API_KEY` on
  every deploy substrate (docker env-file; Fargate template v1.3's fourth
  `NoEcho` parameter and Secrets Manager secret; GCE template v1.4's fourth
  Secret Manager secret). Present, the collector also scrapes Instaclustr's
  per-node platform metrics (host tiles, infra alarms) and dedupes them
  against the direct connection; absent, platform metrics stay off and
  database telemetry is unaffected. `--dry-run` resolves and previews the key
  exactly like a real run; key values from flag or env are trimmed and
  refused if they carry control characters; an absent key omits the
  CloudFormation parameter, so installs pinned to a pre-v1.3 `--template-url`
  copy keep deploying; and a `--template-source` GCE template whose
  `# template-version:` marker differs from the CLI's contract is refused
  before anything is created.

- The gcp collector's IAM database login is scoped to what it monitors (GCE
  template v1.5). `roles/cloudsql.instanceUser` carries an IAM Condition
  naming the monitored instance and its read replicas, and each database
  service's roles are granted only when it hosts the target, so a Cloud SQL
  install no longer carries an AlloyDB grant or vice versa.
  `roles/alloydb.databaseUser` stays project-wide, because AlloyDB exposes no
  resource name a condition can match; the install says so.
  `--allow-project-wide-login` drops the Cloud SQL condition with a warning.
  Existing installs move to the scoped grant on their next
  `dbg collector install --target gcp`.

- `dbg collector upgrade` and an in-place `dbg collector install` now work on
  the gcp target, as they do on aws, instead of requiring an uninstall and a
  re-install. Identity, endpoints, image and networking are read back from the
  deployment; a password-auth collector keeps its stored password unless
  `--db-password` rotates it. A stored setting this dbg cannot model is
  refused rather than dropped.

- `dbgorilla update` is an alias for `dbgorilla upgrade`.

- The install reports where a cluster runs and how it is reachable: the
  provider account it belongs to, its own VPC, its network blocks, and whether
  it was created without public addresses. Account residency and address side
  are independent — a cluster in your own cloud account still has public
  addresses unless it was created private, and is dialled publicly from outside
  its VPC. The VPC is read on AWS, GCP and Azure alike.

- A cluster created without public addresses can only be set up from inside its
  network, so the install checks the route first and says what would make it
  work — the VPN, a peered VPC, or a bastion — instead of timing out. An
  unrecognised route warns and continues, because a route out the same
  interface is indistinguishable from no route at all.

### Fixed

- `dbg collector install --provider instaclustr` now connects to the cluster's
  primary to create the `dbgorilla_monitor` role. It previously used whichever
  node the cluster API listed first; that API reports the same role for every
  PostgreSQL node, so on a multi-node cluster the install failed about half the
  time with `cannot execute CREATE ROLE in a read-only transaction`. The
  primary is identified by `pg_is_in_recovery()`, as the collector already does
  during discovery.

- On a cluster created without public addresses, the temporary firewall rule
  names the address the cluster sees this machine arrive from, rather than its
  public egress address — which admitted the wrong host and still left setup
  unable to connect.

- The install no longer aborts when the cluster's default user cannot grant
  `pg_read_all_data`. On a managed cluster that grant is refused outright —
  PostgreSQL 16 and later require ADMIN OPTION on a role to grant it, and the
  default user holds no membership in it — so the install used to fail at the
  last statement of role setup, having already created a perfectly usable role.
  It now warns and continues, and says what the narrowed role costs: metrics
  are unaffected, because `pg_monitor` already carries the statistics views,
  while schema and topology capture — and running a query or an EXPLAIN against
  a table — need SELECT on the tables involved.

- `dbg collector refresh-firewall` no longer breaks a collector that dials the
  cluster's private addresses. It allowlisted this machine's public egress
  address unconditionally and then retired the recorded rule as stale, which on
  a private path deleted the entry the collector was connecting through. It now
  resolves the same address the install did, and refuses to guess when a
  collector known to be private cannot be resolved.

- The install one-liner is `curl ... | bash`. Piped to `sh`, it failed on
  hosts where `/bin/sh` is dash (Debian, Ubuntu), which has no
  `set -o pipefail`; `dbgorilla upgrade` now prints the `bash` form too.

- A gcp deployment whose revision fails at terraform apply is reported as
  failed, with the reason and the apply log's address. Infrastructure Manager
  completes the operation without an error payload, so the CLI used to print
  success over a `FAILED` deployment.

- The gcp rollout wait no longer returns before the instance is recreated; it
  requires the group's target version and several settled readings in a row.
  A collector that was stopped stays stopped through an update or upgrade.

- A private Artifact Registry image pulls on the gcp target: the boot script
  points Docker's credential helper at the image's registry, so the pull uses
  the VM's service account (which needs `roles/artifactregistry.reader` on the
  repository).

## v0.6.0

### Added

- `dbg collector install --provider instaclustr --cluster-id <id>` monitors a
  NetApp Instaclustr managed PostgreSQL cluster. The install discovers the
  cluster through the Instaclustr Cluster Management API, creates a read-only
  `dbgorilla_monitor` role via the cluster's default user (no superuser, no
  support ticket), allowlists this machine's public IP on the cluster
  firewall, and runs the collector locally in Docker. The database *source*
  (`--provider`) is independent of the deploy substrate (`--target`); other
  targets for this source come later.

- Two Instaclustr API keys with two fates: the provisioning key
  (`--instaclustr-api-key` / `INSTACLUSTR_PROVISIONING_API_KEY`) does the
  setup from your machine and is never stored; the read-only key
  (`--instaclustr-readonly-key` / `INSTACLUSTR_READONLY_API_KEY`) is the only
  one the collector keeps, for node discovery.

- `dbg collector refresh-firewall` re-allowlists the collector's current
  public IP on the Instaclustr cluster firewall and retires the stale rule
  this CLI created for the previous IP — never a rule it does not own. The
  fix for the "my ISP changed my address and the collector went quiet" day-2
  case. On an AWS deploy it allowlists the stack's Elastic IP instead of
  this machine's address.

- `--provider instaclustr --target aws` deploys the collector to Fargate.
  Networking is explicit (`--subnets`/`--security-group-id` — there is no
  RDS instance to discover it from), and by default the task runs behind a
  NAT gateway with an Elastic IP (`--stable-egress`, requiring `--vpc-id`
  and `--nat-subnet-cidr`), so the firewall entry the install creates stays
  valid across every task restart. The stack's new `EgressIP` output is the
  address on the allowlist. Template v1.1 adds the optional
  `InstaclustrApiKey` secret parameter (the read-only key, injected as
  `INSTACLUSTR_API_KEY`) and the stable-egress resources.

- `--provider instaclustr --target gcp` deploys the collector to Compute
  Engine via Infrastructure Manager. Networking is explicit
  (`--region`/`--network` — there is no Cloud SQL instance to discover it
  from), and by default the instance lives in a template-owned subnetwork
  routed through a Cloud NAT with a reserved static address
  (`--stable-egress`, requiring `--nat-subnet-cidr`); the NAT is scoped to
  only that subnetwork, so it never collides with one the VPC already has.
  The deployment's new `egress_ip` output is the address on the allowlist,
  and `refresh-firewall` reads it the way it reads the AWS stack's
  `EgressIP`. GCE template v1.3 adds the stable-egress
  resources, gates the Cloud SQL/AlloyDB project roles behind
  `database_roles` (off for Instaclustr), and drops the secret input
  variables entirely: the CLI writes `<deployment>-server-secret`,
  `-db-password` and `-instaclustr-api-key` to Secret Manager itself, so no
  credential reaches Infrastructure Manager's input values or state.

## v0.5.3

### Added

- `setup-ide` installs a short DBGorilla skill for Claude Code, at
  `~/.claude/skills/dbgorilla/SKILL.md` (or under the project's `.claude/`
  with `--scope project`). Registering the MCP server gave the agent the
  tools but not the habit of using them; the skill triggers on database work
  — SQL, schema, migrations, indexes, slow queries, database errors — and
  says to check the live component before reasoning from the source alone.
  Re-running rewrites it only when the shipped text has changed.

- `setup-ide --remove` undoes the setup: it strips the `dbgorilla` MCP entry
  from the selected clients and removes the skill, leaving every other entry
  and setting in those files untouched, and backing each one up first. There
  was previously no way to un-configure a client short of editing its config
  by hand. It works with no session and no reachable deployment.

- `setup-ide --rotate-key` issues a new MCP API key on purpose, for when you
  believe the current one has been exposed. Every client still holding the
  old key stops working until you re-run `setup-ide` there, and the command
  says so.

- `whoami` now prints the role, the user id and the organization id underneath
  the identity line, without being asked. `whoami` is run to answer an identity
  question, and the answer is usually pasted into a support thread or an issue,
  where the ids are the part that identifies anything. Scripts parsing the
  single line this command used to print should move to `whoami --json`.

- `login --verbose` prints the same block on success. `login` is run to get past
  it rather than to read it, so its default stays one line.

- `doctor` prints the role and the ids under its `Auth + API` line, indented to
  line up with it. `doctor` output exists to be pasted into a support thread,
  and it was the one place that showed who you are without showing anything
  that identifies the account.

### Changed

- `logout` now revokes the MCP API key as well as clearing the login tokens.
  Previously it cleared only the tokens, so an editor configured through
  `setup-ide` kept working after sign-out — and that key does not expire. If
  the deployment cannot be reached, sign-out still completes and says the key
  is still live. The MCP entries in your editors are left in place, and stop
  working; `setup-ide --remove` takes those out.

- `whoami --json` matches the API's own field names: `tenant` is now
  `organization`, `user_id` is now `id`, and `role` is included. `is_admin` is
  gone — it was never populated by any deployment. A script reading the old
  names was reading fields that were always empty, and needs the new ones.

### Fixed

- `setup-ide` no longer invalidates your MCP API key every time it runs. The
  backend issues one key per user and a mint overwrites the stored one, so
  each run silently killed the key already in use — anyone with it configured
  in a second editor, or anywhere outside an editor, found those rejected
  later, at use, with nothing at setup time having said so. `setup-ide` now
  reuses the existing key and mints only when there is none, so configuring
  another client leaves the ones already working alone.

- `login`, `whoami` and `doctor` name your organization instead of printing its
  UUID. The CLI read the organization name, the user id and an admin flag under
  key names the API does not send, so all three arrived empty and the output
  fell back to the raw identifier. Nothing reported an error — the id was simply
  what you saw where the name belonged.

- `login` no longer warns about the identity provider being on its own
  subdomain. Signing in printed two multi-line warnings whose own text said the
  situation was normal — because it is: the identity provider on a sibling
  subdomain of the API is the ordinary deployment. The warning now fires only
  when an endpoint leaves the API's registrable domain, which is the case it was
  written for, and says so in one line naming the host.

- Auto-detecting the sign-in mode no longer reads a broken deployment as one
  without SSO. Every non-200 from the device-config endpoint was treated as
  "this deployment has no SSO" and dropped to a password prompt, so a 502 from
  a proxy in front of a dead backend, a 503 mid-deploy, or a 401 from something
  guarding the path all produced a request for credentials on behalf of a
  deployment that was not working — and discarded the status code that would
  have explained it. Only a 404, the deployment answering that it genuinely has
  no SSO, still falls back to password sign-in. Everything else now names the
  status.

## v0.5.2

### Fixed

- `collector install --target aws` and `collector upgrade --target aws` pin the
  collector to an exact image rather than a tag. A tag left the CloudFormation
  parameter unchanged between releases, so an upgrade had nothing to act on and
  did nothing; and ECS re-pulls a tag whenever a task starts, so the collector
  could change version on a restart nobody asked for. AWS now behaves like a
  local install: upgrade moves it, nothing else does, and `collector status`
  reports the exact version running.

## v0.5.1

### Changed

- Release artifacts are now signed to a Sigstore bundle
  (`<artifact>.sigstore.json`) instead of a detached `.sig`. Signing is
  keyless, and the bundle carries the signature, the signing certificate and
  the transparency-log entry together, so a download can be verified straight
  from the release page:

  ```sh
  cosign verify-blob \
    --bundle dbg-darwin-arm64.sigstore.json \
    --certificate-identity-regexp '^https://github\.com/dbgorilla/dbgorilla-cli/\.github/workflows/release\.yml@refs/tags/' \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    dbg-darwin-arm64
  ```

  Releases up to and including v0.5.0 publish `.sig` files; verify those
  through their build provenance with
  `gh attestation verify <file> --repo dbgorilla/dbgorilla-cli`.

- A prerelease tag no longer bumps the Homebrew formula. The tap upload was
  unconditional, so a release candidate — or a tag cut to exercise the release
  pipeline — would have pointed every `brew upgrade` at a build that was not
  meant for general use.

### Fixed

- `collector upgrade` installs the newest published collector. It previously
  installed a version fixed when the CLI was built, so re-running it could not
  move a collector forward. `--image <repo>:<version>` installs a specific
  version instead.

  Local installs still record an immutable digest, so what a collector is
  running stays exact. On `--target aws` the image resolves when the task
  starts, so a restart can pick up a newer collector without `upgrade` being
  run.

  An upgrade that resolves to what is already running is now a no-op rather
  than a container rebuild.

- `dbg login` printed every device-flow endpoint warning twice. Auto-detecting
  the sign-in mode fetched and validated the device configuration, discarded
  it, and the device flow then fetched and validated the same thing again --
  so a deployment whose Keycloak runs on its own subdomain (the normal case)
  produced four alarming warning blocks for two conditions, on the first
  command after install. The configuration is now fetched once and reused, and
  each warning prints once. The warning text is unchanged.
- A configured API URL that redirects elsewhere now says so. A deployment that
  has moved answers every path with a redirect to its new home, usually the
  site root rather than the matching path. The CLI followed it, landed on a web
  page that returns HTTP 200, and failed while reading JSON — reporting
  `invalid character '<' looking for beginning of value`, which gives the user
  nothing to act on. Redirects to a different host are now refused, and the
  error names the host, states that nothing beyond the original request was
  sent, and gives the command to point at it deliberately. Same-host redirects
  are unaffected.
- Relatedly, an endpoint that answers with a web page rather than JSON is now
  named as such instead of surfacing a decoder error about a stray `<`.
- Auto-detecting the sign-in mode no longer hides a wrong API URL. `dbg login`
  with no `--mode` treated every device-config failure as "this deployment has
  no SSO" and dropped to a password prompt — so a stale URL produced a prompt
  for credentials on behalf of a deployment the CLI never reached, and the error
  explaining it was discarded. A 404 still falls back to password sign-in; a
  deployment that never answered as itself now surfaces the reason.

## v0.5.0

### Changed

- `collector install` now works out what TLS mode the database supports instead
  of making you guess a flag. Stock Postgres ships with `ssl=off`, so the
  documented command used to fail on every standard local setup with "server
  does not support SSL" and a hint pointing the wrong way. The CLI now asks the
  server first (nothing is provisioned at that point) and reacts:

  - A database **on this machine** (loopback, or the Docker host alias) that
    refuses TLS is handled automatically — the traffic never leaves the host —
    and the CLI says so rather than failing.
  - A database **anywhere else** that refuses TLS is never downgraded silently.
    The CLI states plainly that queries and the database password would cross
    the network in clear text and asks for an explicit yes; unattended runs
    (including `--yes`) refuse outright and tell you to pass `--ssl-mode
    disable` if that is genuinely intended.
  - An explicit `--ssl-mode` is always honored and skips the probe entirely,
    and `--target aws` is unchanged.

  `--dry-run` previews the same decision, so it no longer advertises a config
  the real install would not produce.
- A missing `pg_stat_statements` in `shared_preload_libraries` is now a
  preflight **warning** rather than a hard failure. The collector runs and
  reports schema topology without it; it gates query-performance data only.
  Blocking meant a new user had to `ALTER SYSTEM` and restart their database
  before seeing anything work.
- The CLI now defaults its API URL to the hosted production deployment
  (`https://app.dbgorilla.com`) when nothing is configured. Every existing
  configuration layer still overrides it: `--api-url`, `DBGORILLA_API_URL`,
  the user config file, then the system config file. Homebrew installs — which
  cannot know a deployment URL at install time — now work with `dbg login`
  alone; self-hosted deployments are unaffected because their install script
  writes the deployment URL into the user config. `dbg config get api-url` and
  `dbg doctor` report `source: default` when the fallback is in use, and
  commands no longer error with "no DBGorilla API URL configured".

### Fixed

- `collector upgrade` no longer silently downgrades a running collector. The
  version it installs comes from the CLI binary itself when `--image` is not
  given, so running it from an out-of-date `dbg` rolled a newer collector
  backwards and printed "✓ Upgraded" doing it. It now compares the two
  versions first: an older target is refused (with `--allow-downgrade` to
  override), an identical one exits without rebuilding the container, and a
  reference it cannot order — a custom image, a floating tag, a collector
  installed before the version was recorded — proceeds as before.
- Three shipped messages told users to run `dbg install --target aws`, which is
  not a command: `install` lives under `collector`, so anyone who copied the
  printed text got "unknown command". Corrected in the `encode-config` help,
  both stack-parameter errors, and `examples/collector-aws.toml`.
- Preflight's remediation for a failed connection pointed the wrong way: a
  server with TLS *disabled* was told to set `--ssl-mode require (or
  verify-full)`, which fails again. The advice now reflects what actually
  happened, and names `disable` where that is the fix.
- `collector install` no longer reports success over a collector that is
  crash-looping. It re-checks the container's state and restart count after
  start, prints the container's own last output, and names the likely cause
  (commonly a config directory the container runtime cannot bind-mount)
  instead of blaming a private CA.
- Collector secrets fall back to a `0600` file when the OS keyring is
  unavailable, mirroring how login tokens are already stored. Previously the
  install aborted *after* the collector identity had been provisioned, leaving
  an orphaned identity server-side on headless Linux, WSL, and CI hosts.
- Backend errors carrying an HTML body (an SPA catch-all, proxy, or login
  portal answering instead of the API) no longer dump the page into the
  terminal. The CLI names the situation and points at `dbg config get api-url`;
  long JSON bodies are truncated.
- The AWS-target grant instructions (printed after install, or run by
  `--run-grant`) now include `GRANT pg_read_all_data` (PostgreSQL 14+). Without
  it the schema-topology scraper fails on every cycle -- its `pg_dump` needs
  SELECT on the monitored tables, which `pg_monitor` does not confer. Note this
  permits the collector to read table contents; installations that must forbid
  that can omit the grant at the cost of the topology feature. The grant runs
  last, so on PostgreSQL 13 and older every other grant still lands.

## v0.4.0

### Added

- `collector install --target aws` deploys the collector as an AWS Fargate task
  instead of a local Docker container, for monitoring RDS and Aurora Postgres.
  It discovers the database, its subnets, and its security groups, then creates
  a CloudFormation stack holding the ECS cluster, task, IAM roles, log group,
  and a Secrets Manager secret for the collector's credentials. `--target
  docker` remains the default and is unchanged.
- Multi-database collectors. One Fargate collector can monitor several
  databases: pass `--config` a TOML file with a `[[database]]` entry per
  database, or pick them from a checklist when the CLI finds more than one.
- Network-path verification before deploy. The CLI reads the VPC's
  security-group rules and reports whether the collector will actually be
  admitted to each database on its port, with the exact ingress rule to add
  when it won't. This catches the "deployed successfully but silently cannot
  connect" case before the stack is created.
- IAM database authentication by default, with `rds-db:connect` scoped to each
  database's resource ID rather than granted account-wide. The CLI prints the
  SQL a database admin must run, or runs it directly with `--run-grant`.
  `--db-password` opts a database into password authentication instead, and the
  password is stored in Secrets Manager rather than the task definition.
- Per-database query-analysis controls. `--commands` selects which analysis
  queries (`execute_query`, `explain`) the collector may run against each
  database; an interactive checklist appears when the flag is omitted, and
  `--enable-commands=false` forbids them outright.
- The AWS-target lifecycle commands: `collector status`, `logs`, `start`,
  `stop`, `restart`, `upgrade`, and `uninstall` all operate on the Fargate
  deployment when the collector was installed with `--target aws`. The target
  is recorded at install time, so these need no extra flag.
- `collector encode-config`, which encodes a collector config for the
  CloudFormation `CollectorConfig` parameter — for launching the stack by hand
  from the AWS console rather than through the CLI.
- The CloudFormation template is published at a stable URL and versioned on its
  own contract (currently v1.0), independent of the CLI's version. Customers
  can read and security-review the exact file their account will deploy before
  running anything, and `--template-url` deploys a self-hosted copy instead.

### Changed

- The default collector image moves to 0.3.3, which carries RDS certificates in
  the container's system trust root. This matters for the AWS target, where the
  CLI defaults to `verify-full` TLS against RDS and Aurora endpoints.

### Notes

- The AWS target requires HTTPS access to the published template. A CLI that
  cannot reach it fails with an explanatory error rather than deploying a
  possibly-stale local copy; use `--template-url` where egress is restricted.

## v0.3.1

### Changed

- Collector config renames the `keycloak_base_url` key to `auth_base_url`, and
  `collector install` gains an `--auth-url` flag (the old `--keycloak-url` flag
  is deprecated). The former name is still read as a fallback, so existing
  `collector.toml` files and scripts keep working; update them to `auth_base_url`
  at your convenience.

## v0.3.0

### Added

- Colorized status output across commands (login, whoami, doctor, setup-ide,
  collector, config, logout), via a new `--color`/`--no-color` flag pair.
  Color auto-detects a real terminal and honors `NO_COLOR` and `TERM=dumb`,
  so piped or incompatible output stays plain text.

### Fixed

- `dbg login` now honors Ctrl-C during the password-mode credential prompt
  instead of ignoring the interrupt.
- `dbg upgrade` runs `brew upgrade` against the `dbgorilla` formula rather
  than a nonexistent `dbg` formula.
- Preflight gates the `pg_stat_statements` check on the Postgres maintenance
  database, avoiding false failures where the extension isn't present
  cluster-wide.

## v0.2.0

### Added

- `dbg collector` — install and manage a local-dev collector.
- `go install github.com/dbgorilla/dbgorilla-cli/cmd/dbgorilla@latest` support
  via the `cmd/dbgorilla` layout.

### Fixed

- Auth: SSO/device-flow sessions now refresh at Keycloak rather than the
  backend.
- `dbg version` falls back to Go build info for `go install` builds where
  ldflags aren't injected.
- `setup-ide` Claude Code registration is now idempotent; added a
  topology-permission preflight, corrected the OTLP port, and a `--ca-cert`
  hint for private-CA deployments.

## v0.1.4 — Initial release

First release of the DBGorilla CLI.

### Commands

- `dbg login` — Sign in via Keycloak SSO (RFC 8628 device flow) with auto-fallback to username/password.
- `dbg logout` — Clear stored credentials.
- `dbg whoami` — Show the signed-in user and organization.
- `dbg setup-ide` — Mint an MCP API key and register DBGorilla in every detected MCP client. Supports Claude Code (via `claude mcp add` or direct write), Cursor, VS Code, opencode, and Gemini CLI. Detects Claude Desktop and prints manual setup instructions (its remote MCP requires the Settings → Connectors UI flow). Use `--list-clients` to see what's supported and detected; `--client <slug>` to target specific tools; `--scope user|project` to override the per-client default; `--print-config` to emit the JSON entry; `--dry-run` to preview without writing. All writes are merged with backups; existing MCP servers and unrelated config keys are preserved; JSONC files are refused rather than overwritten.
- `dbg doctor` — Verify auth, API reachability, MCP key, and IDE config.
- `dbg config {set, get, unset}` — Manage the deployment URL and other settings.
- `dbg version` — Print version info.

### Distribution

- Homebrew tap: `brew install dbgorilla/tap/dbg`
- On-prem install script served from the customer's DBGorilla backend at `/install.sh` — air-gapped friendly.
- Cross-platform binaries on [GitHub Releases](https://github.com/dbgorilla/dbgorilla-cli/releases).

### Compatibility

Requires a DBGorilla deployment that exposes the Keycloak device-flow auth-config endpoint and the MCP API-key endpoints. Contact your DBGorilla administrator if unsure.

### Notes

- API URL resolution: flag > env > user config > system config (IT-deployed via MDM).
- Tokens persist in the OS keychain (Keychain on macOS, Secret Service on Linux, Credential Manager on Windows) with a `0600` file fallback for headless boxes.
- `dbg setup-ide` shells to `claude mcp add` so managed Claude allowlist policies are respected. Use `--print-admin-allowlist` to get the IT-facing snippet for the Claude admin console.

### TLS / private CA

On-prem deployments using an internal CA need two trust-store updates:

1. **OS-level CA trust** for `dbgorilla` itself (deploy via MDM; `--insecure` works as a stopgap).
2. **`NODE_EXTRA_CA_CERTS`** pointing at the CA bundle for Claude Code. Node doesn't read macOS Keychain on its own; without this, Claude Code rejects the MCP server's certificate even if `curl` and Safari trust it. Do not use `NODE_TLS_REJECT_UNAUTHORIZED=0` — it disables verification for every HTTPS connection in the process. See README for details.
