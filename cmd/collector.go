package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/dbgorilla/dbgorilla-cli/internal/api"
	"github.com/dbgorilla/dbgorilla-cli/internal/collector"
	"github.com/dbgorilla/dbgorilla-cli/internal/config"
	"github.com/dbgorilla/dbgorilla-cli/internal/preflight"
	"github.com/dbgorilla/dbgorilla-cli/internal/style"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Install-path seams. These indirect the three operations in runInstall that
// touch the Docker engine or a live database, so the install workflow can be
// exercised end-to-end in tests with fakes. Production defaults call the real
// implementations.
var (
	// dockerAvailable reports whether a usable Docker engine is reachable.
	dockerAvailable = collector.DockerAvailable
	// runPreflight runs the read-only database preflight against a DSN.
	runPreflight = preflight.Run
	// probeTLS asks the server whether it speaks TLS (seam for tests).
	probeTLS = preflight.ProbeTLS
	// runContainer starts the collector container (`docker run`). Method
	// expression (not a wrapping closure) so the default carries no uncovered
	// statement of its own -- collector.Runner.Run is func(collector.Runner) error.
	runContainer = collector.Runner.Run
	// checkWorkload probes the workload (pg_stat_statements) capability for
	// `dbg collector status`; stubbed in tests to avoid a live DB.
	checkWorkload = preflight.CheckWorkload
)

// AWS-path seams. Same purpose as the block above, for the operations that
// reach a live AWS account: without them the whole `--target aws` workflow is
// only exercisable against a real account with a real RDS instance, which in
// practice means it is exercised for the first time during a customer install.
var (
	awsAvailable      = collector.AwsAvailable
	awsIdentity       = collector.AwsIdentity
	awsAccountID      = collector.AwsAccountID
	awsRegion         = collector.AwsRegion
	discoverAwsTarget = collector.DiscoverAwsTarget
	stackStatus       = collector.StackStatus
	updateComponents  = collector.UpdateComponents
	// The RDS/Aurora collector's own security group, and the database rules
	// that admit it.
	ensureCollectorNetwork  = collector.EnsureCollectorNetwork
	releaseCollectorNetwork = collector.ReleaseCollectorNetwork
	admitCollector          = collector.AdmitCollector
	previewUpdate           = collector.PreviewComponentUpdate
	// deleteStack blocks until the stack is gone, so the security group it
	// held can be removed straight after.
	deleteStack      = collector.DeleteStackAndWait
	upgradeImage     = collector.UpgradeImage
	checkNetworkPath = collector.VerifyNetworkPath
	ensureECSRole    = collector.EnsureECSServiceLinkedRole
	// promptGrantPasswordFn is a seam so tests can answer the per-database
	// admin password prompt.
	promptGrantPasswordFn = promptGrantPassword
	runGrant              = collector.RunGrant
	reachable             = collector.Reachable
	// runFargateDeploy / runFargateDeployQuiet are method expressions (not
	// wrapping closures) so the production defaults carry no uncovered
	// statement of their own.
	runFargateDeploy      = collector.FargateDeploy.Run
	runFargateDeployQuiet = collector.FargateDeploy.RunQuiet
	// containerHealth / containerRecentLogs read the local container's state after
	// start, so the crash-loop diagnosis is reachable without a Docker engine.
	containerHealth     = collector.Runner.Health
	containerRecentLogs = collector.Runner.RecentLogs
	// pinImage resolves an image tag to its digest before a container is
	// replaced, so an upgrade records what actually runs.
	pinImage = collector.PinnedRef
	// pinImageRemote resolves a tag to a digest over the registry's HTTP API,
	// for the AWS path where there is no container runtime to ask.
	pinImageRemote = collector.RemoteDigest
	// latestCollectorRelease asks the public registry for the newest collector
	// release, so tests can answer without reaching it.
	latestCollectorRelease = collector.LatestRelease
	// serveImage loads the collector image the deployment serves, so tests
	// can answer without a deployment or a Docker engine.
	serveImage = loadServedImage
)

func init() {
	installCmd.Flags().String("name", "", "Display name for this database target (prompted if omitted)")
	installCmd.Flags().String("db-host", "localhost", "Database host")
	installCmd.Flags().Int("db-port", 5432, "Database port")
	installCmd.Flags().String("db-name", "", "Comma-separated database names (empty = all databases on the server)")
	installCmd.Flags().String("db-user", "", "Read-only database user (prompted if omitted)")
	installCmd.Flags().String("db-password", "", "Database password (prompted without echo if omitted; or set "+collector.DBPasswordEnv+"). Re-running a gcp install keeps a password-auth collector on its stored password; pass --db-password \"\" to move it to IAM auth")
	installCmd.Flags().String("ssl-mode", "verify-full", "libpq ssl_mode: disable, require, verify-ca, verify-full (defaults to disable for --target docker, whose database is local and non-TLS by definition)")
	installCmd.Flags().String("image", "", "Collector container image (default: the newest collector release, pinned to its exact version)")
	installCmd.Flags().String("image-source", "", "Where a Docker collector's image comes from: auto, deployment or registry (default: the saved image-source, else auto)")
	installCmd.Flags().Bool("yes", false, "Skip confirmation prompts")
	installCmd.Flags().Bool("dry-run", false, "Render config and print the docker command without minting, writing, or starting anything")
	installCmd.Flags().String("auth-url", "", "Override the auth host base URL (default: collector's deployment default)")
	installCmd.Flags().String("keycloak-url", "", "Deprecated: use --auth-url")
	_ = installCmd.Flags().MarkDeprecated("keycloak-url", "use --auth-url instead")
	installCmd.Flags().String("otlp-url", "", "Override the OTLP gateway base URL")
	installCmd.Flags().String("opamp-url", "", "Override the OpAMP websocket base URL")
	installCmd.Flags().String("ca-cert", "", "Path to a PEM CA bundle to trust (for private/internal-CA deployments; defaults to the CLI's ca-cert)")
	installCmd.Flags().Bool("force", false, "Provision even if the database preflight reports failures")

	// --target selects where the collector runs; the cloud targets use the
	// flags below (auto-discovered from the database when omitted).
	installCmd.Flags().String("target", "docker", "Deploy target: 'docker' (local), 'aws' (Fargate), or 'gcp' (Compute Engine)")
	installCmd.Flags().String("db-instance-id", "", "AWS/GCP: RDS instance or Aurora cluster id; Cloud SQL instance or AlloyDB cluster[/instance] (auto-selected if exactly one)")
	installCmd.Flags().String("provider-type", "", "AWS/GCP: force aws_rds, aws_aurora, cloud_sql or alloydb (auto-detected if omitted)")
	installCmd.Flags().String("dbi-resource-id", "", "AWS: RDS DbiResourceId (discovered; scopes rds-db:connect)")
	installCmd.Flags().String("subnets", "", "AWS: comma-separated subnet IDs (discovered from the RDS instance)")
	installCmd.Flags().String("security-group-id", "", "AWS: security group for the collector task (discovered)")
	installCmd.Flags().String("assign-public-ip", "ENABLED", "AWS: ENABLED (default; public-subnet VPCs like the default VPC) or DISABLED (private subnets with a NAT gateway)")
	installCmd.Flags().String("stack-name", collector.DefaultStackName, "AWS: CloudFormation stack name")
	installCmd.Flags().String("template-url", "", "AWS: deploy this CloudFormation template instead of the published one (must be an S3 URL)")
	installCmd.Flags().String("config", "", "AWS: TOML file with [[database]] entries to monitor several databases from one collector (supersedes the single --db-* flags)")
	installCmd.Flags().Bool("enable-commands", false, "Allow all three commands on each new database: real execution plans for slow queries (explain), a copy of optimizer statistics so recommendations can be tested on a replay of your planner (collect_statistics), and read-only checks (execute_query). Without this flag a new database gets explain and collect_statistics: plans only, never your queries; statistics only, never table rows. Checks run in a read-only transaction that is always rolled back, with a 30-second limit and at most 1,000 rows. --enable-commands=false allows none. On MySQL, collect_statistics needs SELECT on mysql.innodb_table_stats and mysql.innodb_index_stats")
	installCmd.Flags().String("commands", "", "Comma-separated commands to allow on every database ("+strings.Join(collector.CommandCatalog("postgres"), ", ")+"). Default: explain and collect_statistics, which return query plans and optimizer statistics and never run your queries or read table rows; an interactive AWS or GCP run asks per database with both ticked. --commands=\"\" allows none")
	installCmd.Flags().Bool("run-grant", false, "AWS: run the IAM grant automatically against each database, needing an admin DB login reachable from here (prompted when interactive; otherwise the SQL is printed)")
	installCmd.Flags().String("grant-user", "", "AWS: admin database user for the one-time grant (default: the database's master user as RDS reports it, else \"postgres\")")
	installCmd.Flags().String("grant-password", "", "AWS: admin database password for --run-grant (prompted without echo if omitted)")
	installCmd.Flags().Bool("grant-only", false, "AWS: only run the one-time IAM grant on the databases named by --db-instance-id / --config (or picked); the collector and its stack are left unchanged")

	uninstallCmd.Flags().Bool("yes", false, "Skip the confirmation prompt")

	logsCmd.Flags().BoolP("follow", "f", false, "Follow log output")
	logsCmd.Flags().String("tail", "100", "Number of trailing log lines to show")

	collectorUpgradeCmd.Flags().String("image", "", "Collector image to upgrade to (default: the newest collector release)")
	collectorUpgradeCmd.Flags().String("image-source", "", "Where a Docker collector's image comes from: auto, deployment or registry (default: the saved image-source, else auto)")
	collectorUpgradeCmd.Flags().Bool("allow-downgrade", false, "Install an older collector version than the one currently running")

	collectorCmd.AddCommand(installCmd, statusCmd, listCmd, logsCmd, startCmd, stopCmd, restartCmd, collectorUpgradeCmd, uninstallCmd, encodeConfigCmd)
	rootCmd.AddCommand(collectorCmd)
}

var collectorCmd = &cobra.Command{
	Use:   "collector",
	Short: "Install and manage a local DBGorilla collector",
	Long: `Run the DBGorilla collector locally (in Docker) to connect a database in
your dev environment to DBGorilla.

  dbg collector install     Provision, configure, and start a collector
  dbg collector status      Show the collector's state and connection
  dbg collector logs        Tail the collector's logs
  dbg collector stop/start  Pause or resume without losing the identity
  dbg collector uninstall   Stop the collector and deprovision its identity

For NetApp Instaclustr sources (--provider instaclustr):
  dbg collector refresh-firewall  Re-allowlist this machine's current IP`,
}

// --- install --------------------------------------------------------------

var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Provision, configure, and start a local collector",
	RunE:  runInstall,
}

func runInstall(cmd *cobra.Command, _ []string) error {
	// A managed-platform *source* (--provider) is orthogonal to the deploy
	// substrate (--target) and takes its own path before the target dispatch.
	// An unknown value must not silently fall through to the docker prompts.
	switch provider, _ := cmd.Flags().GetString("provider"); {
	case provider == "":
	case instaclustrSource(cmd):
		return runInstallInstaclustr(cmd)
	default:
		return fmt.Errorf("unknown --provider %q (expected 'instaclustr'; for RDS vs Aurora use --provider-type with --target aws)", provider)
	}
	switch target, _ := cmd.Flags().GetString("target"); target {
	case "", "docker", "local":
		return runInstallLocal(cmd)
	case "aws", "fargate":
		return runInstallAWS(cmd)
	case "gcp":
		return runInstallGCP(cmd)
	default:
		return fmt.Errorf("unknown --target %q (expected 'docker', 'aws', or 'gcp')", target)
	}
}

func runInstallLocal(cmd *cobra.Command) error {
	if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
		return dryRunInstall(cmd)
	}

	apiURL, err := requireInstallSession(cmd)
	if err != nil {
		return err
	}
	if err := requireNoInstall(); err != nil {
		return err
	}

	// Environment preflight: Docker must be usable before we mint anything.
	if err := dockerAvailable(); err != nil {
		return err
	}

	client, err := requireCollectorSupport(cmd, apiURL)
	if err != nil {
		return err
	}

	// Gather the database target.
	target, err := resolveTarget(cmd)
	if err != nil {
		return err
	}
	password, err := resolveDBPassword(cmd)
	if err != nil {
		return err
	}

	// Reachability preflight from the host (the CLI runs on the host, so the
	// original loopback host is correct here, not the container rewrite).
	if err := checkTargetIsPostgres(cmd, target.HostDial()); err != nil {
		return err
	}

	// Settle the TLS mode against what the server actually supports, before the
	// preflight connects with it. Nothing is provisioned yet, so a refusal here
	// costs the user nothing.
	if err := resolveTLSMode(cmd, &target, password); err != nil {
		return err
	}

	// Deep DB preflight (read-only) before we provision anything, so a
	// misconfigured database never gets a live collector identity.
	report := runPreflight(cmd.Context(), buildDSN(target, password))
	printPreflight(report)
	if report.Failed() {
		if force, _ := cmd.Flags().GetBool("force"); !force {
			return errors.New("database preflight failed; fix the items above, or rerun with --force")
		}
		fmt.Println(style.Warn("Continuing despite preflight failures (--force)."))
	}

	// Resolve + validate the optional CA cert before minting (fail fast).
	caCert, err := resolveCACert(cmd)
	if err != nil {
		return err
	}
	// The image too, so a failed lookup leaves no identity behind.
	image, imageSource, err := resolveDockerImage(cmd, client)
	if err != nil {
		return err
	}

	// Mint the collector identity. The user token authorizes the mint.
	fmt.Println(style.Info("Provisioning collector identity..."))
	creds, err := client.ProvisionCollector()
	if err != nil {
		return err
	}
	fmt.Println(style.Success(fmt.Sprintf("✓ Collector provisioned (agent %s, tenant %s)", creds.AgentID, creds.TenantID)))

	// Render config + materialize secrets. Endpoints come from the mint
	// response (non-prod deployments), with explicit --*-url flags overriding.
	cfg := collector.Build(creds.AgentID, creds.TenantID, target, endpointsFor(creds, cmd))
	rendered, err := cfg.Render()
	if err != nil {
		return err
	}
	if collector.IsLoopback(target.Host) {
		fmt.Println(style.Success(fmt.Sprintf("✓ Rewrote %s -> %s for in-container access", target.Host, collector.DockerHostInternal)))
	}
	return finishDockerInstall(cmd, client, creds, image, imageSource, rendered, password, caCert,
		func(envPath string) error { return collector.WriteEnvFile(envPath, creds.Secret, password) },
		&collector.State{TargetName: target.Name}, func() {},
		"  dbg collector status     # check connection\n"+
			"  dbg collector logs -f    # watch it work")
}

// finishDockerInstall is the shared tail of every docker-target install:
// materialize config + secrets, digest-pin the resolved image, start the
// container (rolling back the identity — plus whatever the caller adds via
// onFail — when it will not start), persist state, and confirm liveness.
// state arrives carrying only the caller's substrate-specific fields; the
// common ones are filled in here. nextSteps is the epilogue body.
func finishDockerInstall(cmd *cobra.Command, client *api.Client, creds *api.CollectorCredentials,
	image, imageSource, rendered, dbPassword, caCert string, writeEnv func(envPath string) error,
	state *collector.State, onFail func(), nextSteps string) error {

	configPath, _ := collector.ConfigPath()
	envPath, _ := collector.EnvPath()
	if err := collector.StoreSecrets(creds.AgentID, creds.Secret, dbPassword); err != nil {
		onFail()
		return err
	}
	if err := collector.WriteConfig(configPath, rendered); err != nil {
		onFail()
		return err
	}
	if err := writeEnv(envPath); err != nil {
		onFail()
		return err
	}
	fmt.Println(style.Success(fmt.Sprintf("✓ Wrote config: %s", configPath)))

	fmt.Println(style.Success(fmt.Sprintf("✓ Collector image: %s (%s)", image, imageSource)))
	warnCommandSupport(image, renderedCommands(rendered))

	// Pin to an immutable digest before running: a tag can be moved, a digest
	// cannot. Already-pinned refs pass through untouched.
	pinned, err := pinImage(image)
	if err != nil {
		onFail()
		return fmt.Errorf("resolving collector image digest: %w", err)
	}
	if pinned != image {
		fmt.Println(style.Success(fmt.Sprintf("✓ Pinned to digest: %s", pinned)))
	}
	image = pinned

	// Run the container.
	runner := collector.Runner{
		Name:        collector.DefaultContainerName,
		Image:       image,
		ConfigPath:  configPath,
		EnvFilePath: envPath,
		CACertPath:  caCert,
	}
	fmt.Println(style.Info(fmt.Sprintf("Starting collector container (%s)...", image)))
	if err := runContainer(runner); err != nil {
		// Roll back the just-minted identity so a failed start never orphans it.
		fmt.Println(style.Warn("Container failed to start; rolling back the provisioned identity..."))
		if derr := client.DeleteCollector(creds.AgentID); derr != nil {
			fmt.Println(style.Warn(fmt.Sprintf("⚠  could not auto-deprovision %s: %v (remove it from the console)", creds.AgentID, derr)))
		}
		collector.ClearSecrets(creds.AgentID)
		_ = os.Remove(configPath)
		_ = os.Remove(envPath)
		onFail()
		return fmt.Errorf("%w\n\nRolled back. Fix Docker and re-run `dbg collector install`", err)
	}

	// Persist state.
	state.AgentID = creds.AgentID
	state.TenantID = creds.TenantID
	state.Domain = creds.Domain
	state.ContainerName = runner.Name
	state.Image = image
	state.ConfigPath = configPath
	state.EnvFilePath = envPath
	state.CACertPath = caCert
	state.CreatedAt = time.Now().UTC()
	if err := collector.SaveState(state); err != nil {
		return err
	}
	fmt.Println(style.Success(fmt.Sprintf("✓ Container started: %s", runner.Name)))

	// A container that starts and immediately dies still "starts" as far as
	// `docker run` is concerned. Confirm it is actually up before reporting a
	// connection problem, or we blame the network for a crash on boot.
	if crashLooping(runner) {
		return errCollectorCrashLooping
	}

	// Verify connection (best-effort; not fatal).
	verifyConnection(client, creds.AgentID, caCert)

	fmt.Println()
	fmt.Println("Collector installed. Next:")
	fmt.Println(nextSteps)
	return nil
}

// dryRunInstall renders the config and prints the docker command the real
// install would run, without contacting the backend, writing files, storing
// secrets, or starting a container. Identity fields are placeholders.
// --- install --target aws --------------------------------------------------

// runInstallAWS deploys the collector to AWS Fargate via CloudFormation. It
// shares the local target's auth + provisioning, but resolves an RDS target
// (IAM auth, no password) and deploys a stack instead of running Docker.
func runInstallAWS(cmd *cobra.Command) error {
	if grantOnly, _ := cmd.Flags().GetBool("grant-only"); grantOnly {
		return runGrantOnlyAWS(cmd)
	}
	apiURL, err := requireInstallSession(cmd)
	if err != nil {
		return err
	}

	// An existing AWS collector isn't a conflict — it's an update: re-run with a
	// different --config / --db-instance-id to change which databases it monitors,
	// in place (no re-mint, no teardown). A local Docker collector still blocks
	// (can't reconcile it here). A dry run takes the same branch, so it previews
	// the update a real re-run would make rather than a fresh install.
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	prior, _, err := priorCloudInstall(false, (*collector.State).IsAWS,
		func(st *collector.State) (string, error) { return stackStatus(st.StackName, st.Region) },
		"stack", func(st *collector.State) string { return st.StackName })
	if err != nil {
		return err
	}
	if prior != nil {
		return runUpdateAWS(cmd, prior, dryRun)
	}

	if err := printCloudIdentity("AWS", awsAvailable, awsIdentity); err != nil {
		return err
	}
	if err := ensureECSServiceRole(dryRun); err != nil {
		return err
	}
	client, err := requireCollectorSupport(cmd, apiURL)
	if err != nil {
		return err
	}

	targets, err := resolveAwsTargets(cmd)
	if err != nil {
		return err
	}
	// Settle each database's auth: --db-password forces password auth; otherwise
	// IAM when it's enabled; otherwise (interactive) offer a password fallback.
	dbPassword := dbPasswordFlag(cmd)
	if err := resolveAwsAuth(cmd, targets, &dbPassword, dryRun); err != nil {
		return err
	}

	// One Fargate task serves every component, so it has one VPC network config:
	// explicit --subnets/--security-group-id, else the first database's.
	subnets, sg := taskNetworking(cmd, targets)
	if len(subnets) == 0 || sg == "" {
		return errors.New("could not determine task networking (no subnets/security group discovered); pass --subnets and --security-group-id")
	}
	ownGroup := wantsOwnSecurityGroup(cmd, targets)

	// Network-path preflight: statically verify (via VPC security-group rules)
	// that the collector's task networking can reach each database, so an
	// unreachable DB is caught here rather than after a deployed collector
	// silently fails to connect. Advisory — a gap warns (and asks, interactively)
	// but --force / non-interactive proceeds.
	//
	// With its own group the install adds the rule that admits it, so checking
	// the database's group would test a path the task will not use.
	if !ownGroup {
		if err := verifyNetworkPath(cmd, sg, subnets, targets); err != nil {
			return err
		}
	}

	stackName, _ := cmd.Flags().GetString("stack-name")
	assignIP, _ := cmd.Flags().GetString("assign-public-ip")
	commandsEnabled := resolveCommands(cmd, targets, awsTargetLabel)
	region := awsRegion()
	accountID, err := awsAccountID()
	if err != nil {
		return err
	}
	templateURL, _ := cmd.Flags().GetString("template-url")
	if err := requireNoRuntime(dryRun,
		func() (string, error) { return stackStatus(stackName, region) },
		"stack", stackName, "--stack-name"); err != nil {
		return err
	}

	// Dry run: validate the template without minting an identity or creating
	// anything. Placeholder identity keeps the template shape valid.
	if dryRun {
		image, _, err := resolveImage(cmd)
		if err != nil {
			return err
		}
		params, secrets, err := collector.AwsStackParams(collector.AwsStackInput{
			AgentID: "DRY-RUN", TenantID: "DRY-RUN",
			Image:           image,
			Region:          region,
			AccountID:       accountID,
			Targets:         targets,
			Subnets:         subnets,
			SecurityGroup:   sg,
			AssignPublicIP:  assignIP,
			CommandsEnabled: commandsEnabled,
			DBPassword:      dbPassword,
		})
		if err != nil {
			return err
		}
		fmt.Printf("\nDry run — validating the template for stack %q (%d database(s), no identity minted):\n", stackName, len(targets))
		if ownGroup {
			printOwnSecurityGroupPlan(stackName, targets)
		}
		printAwsParams(params, secrets)
		return runFargateDeploy(collector.FargateDeploy{
			StackName: stackName, Params: params, Secrets: secrets, DryRun: true, TemplateURL: templateURL,
		})
	}

	// Before the identity is minted, so a failed lookup leaves nothing behind.
	image, imageSource, err := resolveImage(cmd)
	if err != nil {
		return err
	}

	fmt.Println("Provisioning collector identity...")
	creds, err := client.ProvisionCollector()
	if err != nil {
		return err
	}
	fmt.Println(style.Success(fmt.Sprintf("✓ Collector provisioned (agent %s, tenant %s)", creds.AgentID, creds.TenantID)))

	image = pinImageOrWarn(image, "task")
	fmt.Println(style.Success(fmt.Sprintf("✓ Collector image: %s (%s)", image, imageSource)))
	warnCommandSupport(image, commandsOf[collector.AwsTarget](targets))

	var network collector.CollectorNetwork
	if ownGroup {
		network, err = ensureCollectorNetwork(cmd.Context(), region, stackName, subnets, targets)
		if err != nil {
			deprovisionOrWarn(client, creds.AgentID)
			return fmt.Errorf("could not give the collector its own security group: %w "+
				"(pass --security-group-id to run it in an existing group instead)", err)
		}
		sg = network.SecurityGroupID
		fmt.Println(style.Success(fmt.Sprintf("✓ Collector security group %s (no inbound rules); admitted to %d database rule(s)",
			sg, len(network.Rules))))
	}

	params, secrets, err := collector.AwsStackParams(collector.AwsStackInput{
		AgentID:         creds.AgentID,
		TenantID:        creds.TenantID,
		Image:           image,
		Endpoints:       endpointsFor(creds, cmd),
		Region:          region,
		AccountID:       accountID,
		Targets:         targets,
		Subnets:         subnets,
		SecurityGroup:   sg,
		AssignPublicIP:  assignIP,
		CommandsEnabled: commandsEnabled,
		ServerSecret:    creds.Secret,
		DBPassword:      dbPassword,
	})
	if err != nil {
		releaseOwnNetworkOrWarn(cmd.Context(), region, network)
		deprovisionOrWarn(client, creds.AgentID)
		return err
	}

	saveStateOrWarn(&collector.State{
		AgentID:                       creds.AgentID,
		TenantID:                      creds.TenantID,
		Domain:                        creds.Domain,
		Target:                        "aws",
		Image:                         image,
		TargetName:                    targetsSummary(targets),
		StackName:                     stackName,
		Region:                        region,
		CreatedAt:                     time.Now().UTC(),
		CollectorSecurityGroupID:      network.SecurityGroupID,
		CollectorSecurityGroupCreated: network.SecurityGroupCreated,
		DBIngressRules:                network.Rules,
	})

	fmt.Printf("Deploying to Fargate (stack %q, %d database(s))...\n", stackName, len(targets))
	deploy := collector.FargateDeploy{StackName: stackName, Params: params, Secrets: secrets, TemplateURL: templateURL}
	if err := deployStack(deploy, "Deploying to Fargate…"); err != nil {
		// The rollback removes the collector's group and database rules once the
		// stack has let go of them. Whatever it cannot remove is recorded, so
		// `dbg collector uninstall` can finish the job.
		networkReleased := true
		releaseNetwork := func() {
			networkReleased = releaseOwnNetworkOrWarn(context.Background(), region, network)
		}
		kept, derr := cloudDeployFailed(err, client, creds.AgentID, collector.DeployTimeout(), "stack", stackName,
			func() error {
				derr := deleteStackWithSpinner(stackName, region)
				releaseNetwork()
				return derr
			}, releaseNetwork,
			"   Watch it with: dbg collector status\n"+
				"   If it ends up failed, remove it with: dbg collector uninstall\n")
		if kept {
			applyGrants(cmd, targets)
		} else if !networkReleased {
			keepNetworkCleanupRecord(&collector.State{
				AgentID: creds.AgentID, TenantID: creds.TenantID, Domain: creds.Domain,
				Target: "aws", StackName: stackName, Region: region, CreatedAt: time.Now().UTC(),
				CollectorSecurityGroupID:      network.SecurityGroupID,
				CollectorSecurityGroupCreated: network.SecurityGroupCreated,
				DBIngressRules:                network.Rules,
			})
		}
		return derr
	}

	fmt.Println(style.Success(fmt.Sprintf("✓ Collector deploying to Fargate (stack %s).", stackName)))

	applyGrants(cmd, targets)
	return nil
}

// runUpdateAWS updates an already-deployed AWS collector in place to monitor the
// databases now declared by --config / --db-instance-id, reusing its identity,
// secret, and networking — so "add or change a database" is one command with no
// teardown. targets is the full desired set (declarative), not a delta.
//
// dryRun prints the config the update would deploy and changes nothing.
func runUpdateAWS(cmd *cobra.Command, st *collector.State, dryRun bool) error {
	if err := awsAvailable(); err != nil {
		return err
	}
	targets, err := resolveAwsTargets(cmd)
	if err != nil {
		return err
	}
	// Settle auth exactly as the install path does. An update that adds a
	// password-auth database, or that rotates an existing password, has to reach
	// the stack's DbPassword parameter — reusing the previous value would leave
	// ${DBG_DB_PASSWORD} unresolved in the collector's config.
	dbPassword := dbPasswordFlag(cmd)
	if err := resolveAwsAuth(cmd, targets, &dbPassword, dryRun); err != nil {
		return err
	}
	// Per-database commands: the flags when given. Otherwise each database keeps
	// what it runs with now (a database listed in --config takes its list), so an
	// update never turns commands on or off as a side effect. A database new to
	// the collector gets the default, as on install.
	keepCommands := !cmd.Flags().Changed("commands") && !cmd.Flags().Changed("enable-commands")
	if keepCommands {
		for i := range targets {
			if len(targets[i].Commands) > 0 {
				targets[i].Commands = collector.CommandsFor(targets[i].CommandEngine(), targets[i].Commands)
			}
		}
	} else {
		resolveCommands(cmd, targets, awsTargetLabel)
	}
	if dryRun {
		rendered, err := previewUpdate(st.StackName, st.Region, targets, keepCommands)
		if err != nil {
			return err
		}
		fmt.Printf("\nDry run — collector %s is installed (stack %q), so this re-run updates it in place to monitor %d database(s). Config it would deploy:\n",
			st.AgentID, st.StackName, len(targets))
		for _, line := range strings.Split(strings.TrimRight(rendered, "\n"), "\n") {
			fmt.Println("    " + line)
		}
		if st.CollectorSecurityGroupID != "" && st.InstaclustrClusterID == "" {
			fmt.Printf("It would also open outbound ports %v on the collector's security group %s, and admit it to:\n",
				collector.CollectorEgressPortsFor(targets), st.CollectorSecurityGroupID)
			printDBIngressNeeds(targets)
		}
		return nil
	}
	if st.CollectorSecurityGroupID != "" && st.InstaclustrClusterID == "" {
		// The collector runs in its own group: a database added since install
		// has to admit it, or the updated task cannot connect.
		for _, t := range targets {
			if len(t.DBSecurityGroups) == 0 {
				fmt.Println(style.Warn(fmt.Sprintf("⚠  %s's security groups are unknown, so the collector cannot be admitted to it. "+
					"Add an inbound rule on its port from security group %s, or the collector will report no data for it.",
					t.Name, st.CollectorSecurityGroupID)))
			}
		}
		rules, err := admitCollector(cmd.Context(), st.Region, st.CollectorSecurityGroupID, targets)
		// Record the rules before anything else can fail, so uninstall
		// revokes every rule this run added.
		st.DBIngressRules = append(st.DBIngressRules, rules...)
		saveStateOrWarn(st)
		if err != nil {
			return fmt.Errorf("could not admit the collector to the databases' security groups: %w. "+
				"Check that your credentials allow ec2:AuthorizeSecurityGroupIngress, then run the update again", err)
		}
	}
	fmt.Printf("Updating collector %s in place to monitor %d database(s)...\n", st.AgentID, len(targets))
	if err := withSpinner("Updating collector…", func() error {
		return updateComponents(st.StackName, st.Region, targets, dbPassword, keepCommands)
	}); err != nil {
		return err
	}
	st.TargetName = targetsSummary(targets)
	if err := collector.SaveState(st); err != nil {
		fmt.Println(style.Warn(fmt.Sprintf("⚠  updated the stack, but could not update local state: %v", err)))
	}
	fmt.Println(style.Success(fmt.Sprintf("✓ Collector updated (stack %s) — ECS is rolling the task.", st.StackName)))
	applyGrants(cmd, targets)
	return nil
}

// runGrantOnlyAWS runs only the one-time IAM grant on the databases the flags
// (or the picker) name. It never deploys or updates the stack, so retrying the
// grant for just the database that failed cannot change which databases an
// installed collector monitors, as a plain re-run of install would.
func runGrantOnlyAWS(cmd *cobra.Command) error {
	if err := awsAvailable(); err != nil {
		return err
	}
	targets, err := resolveAwsTargets(cmd)
	if err != nil {
		return err
	}
	if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
		fmt.Println("Dry run — the collector is left unchanged; the grant would run:")
		for _, t := range collector.PlanGrants(targets, nil).Targets {
			printGrantFor(t)
		}
		return nil
	}
	if err := cmd.Flags().Set("run-grant", "true"); err != nil {
		return err
	}
	applyGrants(cmd, targets)
	return nil
}

// grantRerunHint is the command that retries one database's grant. It uses
// --grant-only, which leaves the stack alone: a plain re-run of install on a
// machine with a collector updates it to monitor only the databases that run
// names.
func grantRerunHint(t collector.AwsTarget, extra string) string {
	hint := "dbg collector install --target aws --grant-only --db-instance-id " + t.InstanceID
	if t.User != "" && t.User != collector.DefaultDBUser {
		hint += " --db-user " + t.User
	}
	if len(t.Databases) > 0 {
		hint += " --db-name " + strings.Join(t.Databases, ",")
	}
	if extra != "" {
		hint += " " + extra
	}
	return hint
}

// applyGrants either runs the collector's DB grant automatically (--run-grant,
// using an admin login reachable from here) or prints the SQL for the operator
// to run. When a run fails (e.g. a private database unreachable from this host),
// it degrades to printing that database's SQL — so the customer is never stuck.
//
// Which databases need a grant, and whether they are reachable, is decided by
// collector.PlanGrants; this is the prompt-and-print half.
func applyGrants(cmd *cobra.Command, targets []collector.AwsTarget) {
	run, _ := cmd.Flags().GetBool("run-grant")
	// Offer to run it when the flag wasn't set and we have a terminal — but only
	// if the database is actually reachable from here. A private DB usually isn't
	// reachable from where the CLI runs, and offering a run that can only fail is
	// worse than just printing the SQL. An explicit --run-grant still attempts it
	// (the user may be on a bastion and know better), so skip the probe then.
	offer := !run && !cmd.Flags().Changed("run-grant") && interactiveSelectable(cmd)
	var probe func(string) error
	if offer {
		probe = reachable
	}
	plan := collector.PlanGrants(targets, probe)
	if len(plan.Targets) == 0 {
		return
	}
	if offer {
		if len(plan.Unreachable) > 0 {
			fmt.Printf("(%s isn't reachable from here — printing the grant SQL to run where it is.)\n",
				strings.Join(plan.Unreachable, ", "))
		} else {
			printGrantWhy(plan.Targets)
			run = promptYesNo("Run it now? (needs the database's admin password, once)", false)
		}
	}
	if !run {
		fmt.Println("\nFinal step — grant the collector's IAM user access inside each database:")
		if !offer {
			printGrantWhy(plan.Targets)
		}
		for _, t := range plan.Targets {
			printGrantFor(t)
		}
		return
	}

	// Settle every database's admin login before connecting anywhere.
	flagPass, _ := cmd.Flags().GetString("grant-password")
	admins := make([]grantAdmin, len(plan.Targets))
	for i, t := range plan.Targets {
		admins[i] = resolveGrantAdmin(cmd, t)
	}
	passwords := settleGrantPasswords(plan.Targets, admins, flagPass, promptGrantPasswordFn)

	fmt.Println("\nGranting the collector's IAM user access inside each database...")
	for i, t := range plan.Targets {
		admin := admins[i]
		dsn := collector.AdminDSN(admin.user, passwords[i], t)
		if err := runGrant(cmd.Context(), dsn, collector.GrantStatements(t.User, t.Databases)); err != nil {
			reportGrantFailure(t, admin, err)
			continue
		}
		fmt.Println(style.Success(fmt.Sprintf("✓ Granted %s access on %s", t.User, t.InstanceID)))
	}
}

// grantAdmin is the admin login that runs a database's one-time grant, and
// where its name came from — which decides how a rejected login is explained.
type grantAdmin struct {
	user   string
	source grantAdminSource
}

type grantAdminSource int

const (
	grantAdminFromFlag grantAdminSource = iota // --grant-user
	grantAdminFromRDS                          // the master user RDS reports
	grantAdminFallback                         // nothing known: "postgres"
)

// fallbackGrantUser is assumed only when neither --grant-user nor discovery
// names the admin. It is the RDS console's default master username.
const fallbackGrantUser = "postgres"

// resolveGrantAdmin picks the admin login for t's grant: an explicit
// --grant-user wins, then the master user discovery read from RDS, then
// "postgres".
func resolveGrantAdmin(cmd *cobra.Command, t collector.AwsTarget) grantAdmin {
	if u, _ := cmd.Flags().GetString("grant-user"); u != "" {
		return grantAdmin{user: u, source: grantAdminFromFlag}
	}
	if t.MasterUser != "" {
		return grantAdmin{user: t.MasterUser, source: grantAdminFromRDS}
	}
	return grantAdmin{user: fallbackGrantUser, source: grantAdminFallback}
}

// printGrantWhy explains, before anything is asked, why an IAM install still
// needs an admin password: without it the prompt reads as a contradiction.
func printGrantWhy(targets []collector.AwsTarget) {
	user := collector.DefaultDBUser
	if len(targets) > 0 && targets[0].User != "" {
		user = targets[0].User
	}
	fmt.Printf("\nOne-time database setup for IAM login:\n"+
		"  The collector signs in as %q with an IAM token, so it never needs a password.\n"+
		"  Postgres still needs that user created and granted rds_iam once, by an admin login.\n", user)
}

// reportGrantFailure explains a failed grant by its cause and always ends with
// the SQL, so the user is never left without a way to finish.
func reportGrantFailure(t collector.AwsTarget, admin grantAdmin, err error) {
	var msg string
	switch collector.ClassifyGrantError(err) {
	case collector.GrantFailedAuth:
		msg = fmt.Sprintf("⚠  %s rejected the admin login %q: wrong password, or no such user.", t.InstanceID, admin.user)
		switch admin.source {
		case grantAdminFallback:
			msg += fmt.Sprintf("\n   RDS didn't report this database's admin user, so %q was assumed. "+
				"The RDS console shows it under Configuration → Master username.", admin.user)
		case grantAdminFromRDS:
			msg += fmt.Sprintf("\n   %q is this database's master user, as RDS reports it; check the password.", admin.user)
		}
		msg += "\n   Re-run with the right login:  " + grantRerunHint(t, "--grant-user <admin-user>") +
			"\n   Or run this SQL as an admin:"
	case collector.GrantFailedPrivilege:
		msg = fmt.Sprintf("⚠  %q signed in to %s but isn't allowed to create or grant roles (%v).\n"+
			"   Use the database's master user:  %s\n"+
			"   Or run this SQL as one:", admin.user, t.InstanceID, err, grantRerunHint(t, "--grant-user <master-user>"))
	case collector.GrantFailedTLS:
		msg = fmt.Sprintf("⚠  couldn't verify %s's TLS certificate (%v).\n"+
			"   Run this SQL from a client that trusts the database's certificate authority"+
			" (for RDS, sslrootcert=global-bundle.pem from https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem).\n"+
			"   Or re-run with the right CA bundle (AWS GovCloud and China regions publish their own):"+
			"  PGSSLROOTCERT=<bundle.pem> %s\n"+
			"   The SQL to run:",
			t.InstanceID, err, grantRerunHint(t, ""))
	case collector.GrantFailedUnreachable:
		msg = fmt.Sprintf("⚠  couldn't reach %s from here (%v).\n"+
			"   A private database often isn't reachable from where you run the CLI — run this SQL where it is:", t.InstanceID, err)
	default:
		msg = fmt.Sprintf("⚠  the grant on %s failed (%v).\n   Run this SQL as an admin where the database is reachable:", t.InstanceID, err)
	}
	fmt.Println(style.Warn(msg))
	printGrantFor(t)
}

// deployStack runs a Fargate deploy under a spinner when interactive (output
// captured, shown only on failure); non-interactive streams CloudFormation
// progress so CI logs stay useful.
func deployStack(deploy collector.FargateDeploy, title string) error {
	if !interactiveTerminal() {
		return runFargateDeploy(deploy)
	}
	var out string
	err := withSpinner(title, func() error {
		var e error
		out, e = runFargateDeployQuiet(deploy)
		return e
	})
	if err != nil && out != "" {
		fmt.Println(out)
	}
	return err
}

func printGrantFor(t collector.AwsTarget) {
	if t.MasterUser != "" {
		fmt.Printf("    -- on %s, connected as its admin user (%q):\n", t.InstanceID, t.MasterUser)
	} else {
		fmt.Printf("    -- on %s, connected as an admin user:\n", t.InstanceID)
	}
	for _, s := range collector.GrantStatements(t.User, t.Databases) {
		fmt.Printf("    %s\n", s)
	}
}

// settleGrantPasswords returns the admin password for each target's grant,
// in targets order. An explicit --grant-password applies to every database.
// Otherwise each database is asked for separately: the same admin name (RDS's
// default "postgres", typically) rarely means the same password on another
// instance, so a password is only ever reused for a database when the user
// asks to by leaving that database's prompt blank. One database means one
// prompt.
func settleGrantPasswords(targets []collector.AwsTarget, admins []grantAdmin, flagPass string,
	ask func(admin grantAdmin, instance, reuseFrom string) string) []string {
	passwords := make([]string, len(targets))
	if flagPass != "" {
		for i := range passwords {
			passwords[i] = flagPass
		}
		return passwords
	}
	type key struct{ instance, user string }
	asked := map[key]int{}          // instance+user -> index already answered
	lastForUser := map[string]int{} // admin user -> index of its latest answer
	for i, t := range targets {
		k := key{t.InstanceID, admins[i].user}
		if j, ok := asked[k]; ok {
			passwords[i] = passwords[j]
			continue
		}
		reuseFrom := ""
		prev, hasPrev := lastForUser[admins[i].user]
		if hasPrev {
			reuseFrom = targets[prev].InstanceID
		}
		pass := ask(admins[i], t.InstanceID, reuseFrom)
		if pass == "" && hasPrev {
			pass = passwords[prev]
		}
		passwords[i] = pass
		asked[k] = i
		lastForUser[admins[i].user] = i
	}
	return passwords
}

// promptGrantPassword asks for the admin password of one database. reuseFrom,
// when set, names an earlier database with the same admin user whose password
// a blank answer reuses.
func promptGrantPassword(admin grantAdmin, instance, reuseFrom string) string {
	label := fmt.Sprintf("Admin password for %q on %s (used once for this grant, not stored)", admin.user, instance)
	if admin.source == grantAdminFromRDS {
		label = fmt.Sprintf("Password for %q, %s's master user (used once for this grant, not stored)", admin.user, instance)
	}
	if reuseFrom != "" {
		label += fmt.Sprintf("; leave blank to reuse the one entered for %s", reuseFrom)
	}
	return promptPasswordOptional(label)
}

// resolveAwsTargets resolves every database the collector will monitor: the N
// entries of a --config file, or the single database described by the --db-*
// flags. Each is discovery-completed into a full AwsTarget.
func resolveAwsTargets(cmd *cobra.Command) ([]collector.AwsTarget, error) {
	if path, _ := cmd.Flags().GetString("config"); path != "" {
		return resolveAwsTargetsFromConfig(path)
	}
	get := func(name string) string { v, _ := cmd.Flags().GetString(name); return v }

	// No specific database named + a real terminal: discover the candidates and
	// let the user check off one or more — the interactive multi-database path.
	if get("db-instance-id") == "" && interactiveSelectable(cmd) {
		seed := collector.AwsTarget{User: get("db-user"), SSLMode: get("ssl-mode"), ProviderType: get("provider-type")}
		if dbPasswordFlag(cmd) != "" {
			seed.AuthMethod = "password"
		}
		one, err := discoverAwsTarget("", seed.ProviderType, seed)
		var amb *collector.AmbiguousTargetError
		switch {
		case errors.As(err, &amb):
			chosen, perr := pickTargets(amb)
			if perr != nil {
				return nil, perr
			}
			return discoverChoices(chosen, seed)
		case err == nil:
			return []collector.AwsTarget{one}, nil // exactly one — nothing to pick
		}
		// zero candidates or another error: fall through to the single path,
		// which surfaces the actionable message.
	}

	t, err := resolveAwsTarget(cmd)
	if err != nil {
		return nil, err
	}
	return []collector.AwsTarget{t}, nil
}

// pickTargets shows a filterable multi-select of the ambiguous candidates and
// returns the chosen ones — the interactive route to a multi-database collector.
func pickTargets(amb *collector.AmbiguousTargetError) ([]collector.TargetChoice, error) {
	cands := amb.Candidates()
	byID := make(map[string]collector.TargetChoice, len(cands))
	opts := make([]huh.Option[string], 0, len(cands))
	for _, c := range cands {
		byID[c.ID] = c
		opts = append(opts, huh.NewOption(fmt.Sprintf("%s (%s)", c.ID, collector.ProviderLabel(c.ProviderType)), c.ID))
	}
	var picked []string
	ms := huh.NewMultiSelect[string]().
		Title("Select the databases to monitor").
		Description("space toggles · / filters · enter confirms").
		Options(opts...).
		Filterable(true).
		Validate(func(sel []string) error {
			if len(sel) == 0 {
				return errors.New("select at least one database")
			}
			return nil
		}).
		Value(&picked)
	if err := runForm(ms); err != nil {
		return nil, err
	}
	out := make([]collector.TargetChoice, 0, len(picked))
	for _, id := range picked {
		out = append(out, byID[id])
	}
	return out, nil
}

// discoverChoices discovery-completes each picked candidate into a full target.
func discoverChoices(choices []collector.TargetChoice, seed collector.AwsTarget) ([]collector.AwsTarget, error) {
	targets := make([]collector.AwsTarget, 0, len(choices))
	for _, c := range choices {
		t, err := discoverAwsTarget(c.ID, c.ProviderType, seed)
		if err != nil {
			return nil, fmt.Errorf("resolving %q: %w", c.ID, err)
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// resolveAwsTargetsFromConfig loads a multi-database file and discovery-completes
// each entry (explicit fields in the file win; the rest is discovered).
func resolveAwsTargetsFromConfig(path string) ([]collector.AwsTarget, error) {
	cfg, err := collector.LoadAwsConfig(path)
	if err != nil {
		return nil, err
	}
	targets := make([]collector.AwsTarget, 0, len(cfg.Databases))
	for _, d := range cfg.Databases {
		seed := d.Seed()
		t := seed
		if !seed.Complete() {
			t, err = discoverAwsTarget(seed.InstanceID, seed.ProviderType, seed)
			if err != nil {
				return nil, fmt.Errorf("resolving database %q: %w", seed.InstanceID, err)
			}
		} else {
			if t.ProviderType == "" {
				t.ProviderType = "aws_rds"
			}
			if t.User == "" {
				t.User = collector.DefaultDBUser
			}
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// taskNetworking picks the single VPC network config the Fargate task runs with:
// explicit --subnets/--security-group-id win; otherwise the first database's
// discovered networking (every monitored database must be reachable from it).
func taskNetworking(cmd *cobra.Command, targets []collector.AwsTarget) (subnets []string, sg string) {
	if v, _ := cmd.Flags().GetString("subnets"); v != "" {
		subnets = splitCSV(v)
	} else if len(targets) > 0 {
		subnets = targets[0].Subnets
	}
	if v, _ := cmd.Flags().GetString("security-group-id"); v != "" {
		sg = v
	} else if len(targets) > 0 {
		sg = targets[0].SecurityGroup
	}
	return subnets, sg
}

// wantsOwnSecurityGroup reports whether the Fargate task gets a security group
// of its own (no inbound rules) instead of running in the first database's.
// The database's group usually admits more than the collector should be
// reachable from. Not when --security-group-id names one, and not when a
// database's security groups are unknown (it skipped discovery), since then
// there is nothing to admit the new group to and the task could not connect.
func wantsOwnSecurityGroup(cmd *cobra.Command, targets []collector.AwsTarget) bool {
	if v, _ := cmd.Flags().GetString("security-group-id"); v != "" {
		return false
	}
	for _, t := range targets {
		if len(t.DBSecurityGroups) == 0 {
			fmt.Println(style.Warn(fmt.Sprintf("⚠  %s's security groups are unknown, so the collector runs in the "+
				"database's group. Pass --security-group-id to choose one.", t.Name)))
			return false
		}
	}
	return len(targets) > 0
}

// printOwnSecurityGroupPlan says, in a dry run, what the install would create.
func printOwnSecurityGroupPlan(stackName string, targets []collector.AwsTarget) {
	fmt.Printf("Would create security group %s (no inbound rules; outbound to ports %v) and admit it to:\n",
		collector.CollectorSecurityGroupName(stackName), collector.CollectorEgressPortsFor(targets))
	printDBIngressNeeds(targets)
}

// printDBIngressNeeds lists the database security group rules that admit the
// collector's group. One that already exists is left as it is.
func printDBIngressNeeds(targets []collector.AwsTarget) {
	for _, n := range collector.DBIngressNeeds(targets) {
		fmt.Printf("  %s on port %d\n", n.GroupID, n.Port)
	}
}

// deleteStackWithSpinner deletes the stack and waits until it is gone.
func deleteStackWithSpinner(stackName, region string) error {
	return withSpinner(fmt.Sprintf("Deleting stack %s…", stackName), func() error {
		return deleteStack(stackName, region)
	})
}

// keepNetworkCleanupRecord saves a record of only what is left to remove: the
// collector's security group and database rules, after the stack is deleted
// and the identity deprovisioned. Without it the group and rules would be left
// with nothing that names them.
func keepNetworkCleanupRecord(st *collector.State) {
	saveStateOrWarn(&collector.State{
		AgentID:                       st.AgentID,
		TenantID:                      st.TenantID,
		Domain:                        st.Domain,
		Target:                        "aws",
		StackName:                     st.StackName,
		Region:                        st.Region,
		CreatedAt:                     st.CreatedAt,
		CollectorSecurityGroupID:      st.CollectorSecurityGroupID,
		CollectorSecurityGroupCreated: st.CollectorSecurityGroupCreated,
		DBIngressRules:                st.DBIngressRules,
		PendingNetworkCleanup:         true,
	})
	fmt.Println(style.Warn("⚠  The collector's security group or database rules are still in place. " +
		"Run `dbg collector uninstall` to remove them."))
}

// releaseOwnNetworkOrWarn removes what EnsureCollectorNetwork made, saying so
// when it cannot. It reports whether everything is gone.
func releaseOwnNetworkOrWarn(ctx context.Context, region string, net collector.CollectorNetwork) bool {
	if len(net.Rules) == 0 && !net.SecurityGroupCreated {
		return true
	}
	if err := releaseCollectorNetwork(ctx, region, net); err != nil {
		fmt.Println(style.Warn(fmt.Sprintf("⚠  Could not remove the collector's security group or its rules: %v", err)))
		for _, r := range net.Rules {
			fmt.Printf("     aws ec2 revoke-security-group-ingress --group-id %s --security-group-rule-ids %s --region %s\n",
				r.GroupID, r.RuleID, region)
		}
		if net.SecurityGroupCreated && net.SecurityGroupID != "" {
			fmt.Printf("     aws ec2 delete-security-group --group-id %s --region %s\n", net.SecurityGroupID, region)
		}
		return false
	}
	if len(net.Rules) > 0 {
		fmt.Println(style.Success(fmt.Sprintf("✓ Removed %d database security group rule(s) for the collector", len(net.Rules))))
	}
	if net.SecurityGroupCreated && net.SecurityGroupID != "" {
		fmt.Println(style.Success(fmt.Sprintf("✓ Collector security group %s removed", net.SecurityGroupID)))
	}
	return true
}

// verifyNetworkPath runs the static VPC reachability check and reports it: a
// reachable database prints a ✓, an unreachable or unverifiable one prints a ⚠
// with the exact fix and — when interactive and not --force — asks whether to
// continue. A failure of the check itself (e.g. missing ec2:Describe*
// permissions) never hard-blocks the install; it warns and proceeds.
func verifyNetworkPath(cmd *cobra.Command, sg string, subnets []string, targets []collector.AwsTarget) error {
	findings, err := checkNetworkPath(cmd.Context(), sg, subnets, targets)
	if err != nil {
		fmt.Println(style.Warn(fmt.Sprintf("⚠  could not verify the network path (%v); continuing", err)))
		return nil
	}
	blocked := false
	for _, f := range findings {
		if f.Reachable {
			fmt.Println(style.Success(fmt.Sprintf("✓ Network path: %s reachable on port %d — %s", f.Target, f.Port, f.Detail)))
			continue
		}
		blocked = true
		fmt.Println(style.Warn(fmt.Sprintf("⚠  Network path: %s — %s", f.Target, f.Detail)))
		if f.Remediation != "" {
			fmt.Printf("     fix: %s\n", f.Remediation)
		}
	}
	if force, _ := cmd.Flags().GetBool("force"); blocked && !force {
		if !confirm(cmd, "Some databases may be unreachable from the collector. Continue anyway?") {
			return errors.New("aborted; fix the security-group rule above, or pass --force to deploy anyway")
		}
	}
	return nil
}

// ensureECSServiceRole makes sure the account has ECS's service-linked role
// before anything is minted or deployed. In an account that has never used ECS
// the role is missing, and the stack's cluster fails on first install while
// ECS creates it. A real run creates it here; a dry run reports that it will.
// Only a role that is missing and can't be created stops the install — a
// failed lookup warns, since the role most likely exists.
func ensureECSServiceRole(dryRun bool) error {
	status, err := ensureECSRole(dryRun)
	switch status {
	case collector.ECSRolePresent:
		return nil
	case collector.ECSRoleCreated:
		fmt.Println(style.Success(fmt.Sprintf("✓ Created the %s role (first use of ECS in this account)",
			collector.ECSServiceLinkedRoleName)))
		return nil
	case collector.ECSRoleMissing:
		if err != nil {
			return err
		}
		fmt.Println(style.Warn(fmt.Sprintf("⚠  This account has never used ECS: a real install will first create the %s role "+
			"(needs iam:CreateServiceLinkedRole, or an administrator can run: %s)",
			collector.ECSServiceLinkedRoleName, collector.ECSRoleCreateCommand)))
		return nil
	default:
		fmt.Println(style.Warn(fmt.Sprintf("⚠  %v\n   Continuing. If the deploy fails with \"Unable to assume the service linked role\", "+
			"have an administrator run: %s", err, collector.ECSRoleCreateCommand)))
		return nil
	}
}

// targetsSummary is a short human label for the monitored databases, stored in
// state and shown by `status` (e.g. "prod-pg" or "prod-pg (+2 more)").
func targetsSummary(targets []collector.AwsTarget) string {
	if len(targets) == 0 {
		return ""
	}
	if len(targets) == 1 {
		return targets[0].Name
	}
	return fmt.Sprintf("%s (+%d more)", targets[0].Name, len(targets)-1)
}

// resolveAwsTarget gathers explicit --db-* flags, then auto-discovers the rest
// from the RDS instance. A fully-specified target skips discovery entirely.
func resolveAwsTarget(cmd *cobra.Command) (collector.AwsTarget, error) {
	get := func(name string) string { v, _ := cmd.Flags().GetString(name); return v }
	provider := get("provider-type")
	t := collector.AwsTarget{
		Name:          get("name"),
		InstanceID:    get("db-instance-id"),
		DbiResourceID: get("dbi-resource-id"),
		User:          get("db-user"),
		SSLMode:       get("ssl-mode"),
		ProviderType:  provider,
		Databases:     splitCSV(get("db-name")),
		Subnets:       splitCSV(get("subnets")),
		SecurityGroup: get("security-group-id"),
	}
	// A --db-password opts this database into password auth instead of IAM.
	if dbPasswordFlag(cmd) != "" {
		t.AuthMethod = "password"
	}
	if t.Complete() {
		if t.ProviderType == "" {
			t.ProviderType = "aws_rds"
		}
		if t.User == "" {
			t.User = collector.DefaultDBUser
		}
		return t, nil
	}
	target, err := discoverAwsTarget(t.InstanceID, provider, t)
	// When auto-selection is ambiguous and we have a real terminal, let the
	// user pick instead of failing. Non-interactive (piped/CI/--yes) keeps the
	// old behavior: surface the error and ask for --db-instance-id.
	var amb *collector.AmbiguousTargetError
	if errors.As(err, &amb) && interactiveSelectable(cmd) {
		choice, perr := pickTarget(amb, ", or --config to monitor several")
		if perr != nil {
			return collector.AwsTarget{}, perr
		}
		return discoverAwsTarget(choice.ID, choice.ProviderType, t)
	}
	return target, err
}

// interactiveSelectable reports whether we can prompt the user to choose: stdin
// is a terminal and they didn't pass --yes (which means "no prompts").
func interactiveSelectable(cmd *cobra.Command) bool {
	if yes, _ := cmd.Flags().GetBool("yes"); yes {
		return false
	}
	return stdinIsTerminal()
}

// pickTarget prints the ambiguous candidates and reads the user's choice.
// moreHint names any further way out, appended to the --db-instance-id hint.
func pickTarget(amb *collector.AmbiguousTargetError, moreHint string) (collector.TargetChoice, error) {
	cands := amb.Candidates()
	fmt.Println("Multiple databases found. Select one to monitor:")
	for i, c := range cands {
		fmt.Printf("  [%d] %s (%s)\n", i+1, c.ID, collector.ProviderLabel(c.ProviderType))
	}
	fmt.Printf("  (or re-run with --db-instance-id%s)\n", moreHint)
	choice := prompt("Enter a number", "1")
	n, err := strconv.Atoi(strings.TrimSpace(choice))
	if err != nil || n < 1 || n > len(cands) {
		return collector.TargetChoice{}, fmt.Errorf("invalid selection %q; re-run with --db-instance-id", choice)
	}
	return cands[n-1], nil
}

// resolveAwsAuth prints each target and settles its auth. Password auth is used
// when --db-password was given; when IAM auth isn't enabled on a database and we
// have a terminal (single database, real run), it offers a password fallback
// rather than only warning; otherwise it warns and confirms.
func resolveAwsAuth(cmd *cobra.Command, targets []collector.AwsTarget, dbPassword *string, dryRun bool) error {
	for i := range targets {
		t := &targets[i]
		fmt.Println(style.Success(fmt.Sprintf("✓ Target database: %s (%s)", t.InstanceID, t.Host)))
		if t.AuthMethod == "password" || t.IAMAuthOn {
			continue // password already chosen, or IAM available (the default)
		}
		// IAM DB auth isn't enabled. Offer password auth as the fallback.
		if len(targets) == 1 && !dryRun && *dbPassword == "" && interactiveSelectable(cmd) {
			fmt.Printf("  IAM database authentication isn't enabled on %s.\n", t.InstanceID)
			if pw := promptPasswordOptional("  Enter a read-only DB password to use password auth (blank = keep IAM)"); pw != "" {
				t.AuthMethod = "password"
				*dbPassword = pw
				continue
			}
		}
		fmt.Println(style.Warn(fmt.Sprintf("⚠  IAM database authentication is not enabled on %s — enable it "+
			"(RDS console → Modify → 'IAM DB authentication') or the collector cannot connect.", t.InstanceID)))
		if !confirm(cmd, "Continue anyway?") {
			return errors.New("aborted")
		}
	}
	return nil
}

// commandsForcedOff reports an explicit hard "no query analysis" — for policies
// that forbid the collector issuing any queries: --enable-commands=false, or
// --commands="" (an explicitly empty list). Unlike the default, it also clears
// lists that came from --config.
func commandsForcedOff(cmd *cobra.Command) bool {
	if cmd.Flags().Changed("commands") {
		v, _ := cmd.Flags().GetString("commands")
		return strings.TrimSpace(v) == "" // --commands="" = off
	}
	if cmd.Flags().Changed("enable-commands") {
		v, _ := cmd.Flags().GetBool("enable-commands")
		return !v
	}
	return false
}

// promptCommands shows a per-database checklist of the engine's query-analysis
// commands, with explain and collect_statistics ticked: neither runs the
// query or reads a row, so they are the default; execute_query is opt-in.
// Unticking everything grants none. On error/cancel there is no answer, so
// the database gets the default.
// An engine with no catalog has nothing to ask about.
func promptCommands(engine, label string) []string {
	catalog := collector.CommandCatalog(engine)
	if len(catalog) == 0 {
		return nil
	}
	defaults := collector.DefaultCommands(engine)
	opts := make([]huh.Option[string], 0, len(catalog))
	for _, c := range catalog {
		opts = append(opts, huh.NewOption(commandLabel(c), c).Selected(slices.Contains(defaults, c)))
	}
	picked := append([]string(nil), defaults...)
	ms := huh.NewMultiSelect[string]().
		Title(fmt.Sprintf("Allow DBGorilla to analyse slow queries on %s?", label)).
		Description("explain and collect_statistics are on by default: plans only, never your queries;\n" +
			"statistics only, never table rows, so recommendations can be tested before you see them.\n" +
			"execute_query is read-only and bounded: a rolled-back transaction, 30 seconds, 1,000 rows.\n" +
			"space toggles · enter confirms · none = off for this database").
		Options(opts...).
		Value(&picked)
	if err := runForm(ms); err != nil {
		return defaults
	}
	if len(picked) == 0 {
		return nil // CommandsFor treats an empty request as "all"
	}
	return collector.CommandsFor(engine, picked)
}

// commandLabel is the human-facing description of a command in the picker.
func commandLabel(cmd string) string {
	switch cmd {
	case collector.CmdExecuteQuery:
		return "execute_query — read-only checks on system views"
	case collector.CmdExplain:
		return "explain (on by default) — real execution plans; plan only, the query never runs"
	case collector.CmdCollectStatistics:
		return "collect_statistics (on by default) — copy optimizer statistics, no rows, so recommendations can be tested"
	default:
		return cmd
	}
}

// promptYesNo asks a themed yes/no with the given default. Callers gate on
// interactiveSelectable, so this only runs with a real terminal.
func promptYesNo(question string, defaultYes bool) bool {
	v := defaultYes
	if err := runForm(huh.NewConfirm().Title(question).Affirmative("Yes").Negative("No").Value(&v)); err != nil {
		return defaultYes
	}
	return v
}

// promptPasswordOptional reads a password without echo; returns "" if left blank.
func promptPasswordOptional(label string) string {
	var v string
	if err := runForm(huh.NewInput().Title(label).EchoMode(huh.EchoModePassword).Value(&v)); err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// printAwsParams prints the stack's deploy parameters for a dry run, decoding
// the config so it shows the TOML that would be deployed rather than an opaque
// blob. Secrets never enter the printable params map (AwsStackParams keeps them
// apart by construction); only their presence is shown, derived as a boolean so
// no code path prints a credential. The list of secret parameters comes from
// the same source AwsStackParams builds its map from, so a secret added there
// can never be missing from this report.
func printAwsParams(params, secrets map[string]string) {
	printDeployParams(params, nil, "CollectorConfig")
	printSecretPresence(collector.AwsSecretParamKeys(), secrets)
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func dryRunInstall(cmd *cobra.Command) error {
	target, err := resolveTarget(cmd)
	if err != nil {
		return err
	}
	// Preview the TLS mode the real run would settle on, or the dry run would
	// advertise a config the install does not produce. Never prompts here.
	previewTLSMode(cmd, &target)
	cfg := collector.Build("<minted-on-install>", "<minted-on-install>", target, endpointsFromFlags(cmd))
	rendered, err := cfg.Render()
	if err != nil {
		return err
	}
	configPath, _ := collector.ConfigPath()
	envPath, _ := collector.EnvPath()
	image := "<the collector image this deployment serves>"
	if src, err := imageSourceFor(cmd); err != nil {
		return err
	} else if src != config.ImageSourceDeployment || cmd.Flags().Changed("image") {
		if image, _, err = resolveImage(cmd); err != nil {
			return err
		}
	}
	caCert := requestedCACert(cmd)
	if caCert != "" {
		if abs, err := filepath.Abs(caCert); err == nil {
			caCert = abs
		}
	}
	runner := collector.Runner{
		Name:        collector.DefaultContainerName,
		Image:       image,
		ConfigPath:  configPath,
		EnvFilePath: envPath,
		CACertPath:  caCert,
	}

	fmt.Println(style.Info("DRY RUN — nothing was provisioned, written, or started."))
	fmt.Println()
	if collector.IsLoopback(target.Host) {
		fmt.Println(style.Info(fmt.Sprintf("Would rewrite %s -> %s for in-container access.", target.Host, collector.DockerHostInternal)))
	}
	fmt.Println(style.Info(fmt.Sprintf("Would write config:   %s", configPath)))
	fmt.Println(style.Info(fmt.Sprintf("Would write env-file: %s (0600; %s, %s)", envPath, collector.SecretEnv, collector.DBPasswordEnv)))
	fmt.Println()
	fmt.Println(style.Info("--- collector.toml ---"))
	fmt.Print(rendered)
	fmt.Println(style.Info("--- docker command ---"))
	fmt.Println(runner.RunCommandString())
	if note := runner.CANote(); note != "" {
		fmt.Println(style.Warn(note))
	}
	return nil
}

// --- status ---------------------------------------------------------------

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the local collector's state and connection",
	RunE:  runStatus,
}

func runStatus(cmd *cobra.Command, _ []string) error {
	st, err := collector.LoadState()
	if err != nil {
		return err
	}
	if st == nil {
		fmt.Println(style.Warn("No collector installed. Run: dbg collector install"))
		return nil
	}

	if st.IsAWS() {
		return awsStatus(cmd, st)
	}
	if st.IsGCP() {
		return gcpStatus(cmd, st)
	}
	if st.IsHelm() {
		return helmStatus(cmd, st)
	}

	runner := collector.Runner{Name: st.ContainerName}
	exists, running, _ := runner.Running()

	fmt.Printf("Agent:      %s\n", st.AgentID)
	fmt.Printf("Tenant:     %s\n", st.TenantID)
	fmt.Printf("Target:     %s\n", st.TargetName)
	fmt.Printf("Image:      %s\n", st.Image)
	fmt.Printf("Config:     %s\n", st.ConfigPath)
	switch {
	case !exists:
		fmt.Println(style.Error("Container:  missing (run `dbg collector install` again or `dbg collector start`)"))
	case running:
		fmt.Println(style.Success("Container:  running"))
	default:
		fmt.Println(style.Warn("Container:  stopped (run `dbg collector start`)"))
	}

	// Live control-plane status (best-effort).
	printConnectionStatus(cmd, st.AgentID)

	// Workload capability (best-effort): re-probe pg_stat_statements in the
	// `postgres` maintenance DB the collector uses to gate workload, so the
	// "topology works but the Queries views are empty" case is diagnosable here
	// rather than only at install time (dbgorilla-cli#14).
	printWorkloadStatus(cmd.Context(), st)
	return nil
}

// printConnectionStatus prints the collector's control-plane connection state
// (best-effort; silent when not logged in). Shared by the docker + aws status.
func printConnectionStatus(cmd *cobra.Command, agentID string) {
	if _, err := requireLogin(); err != nil {
		return
	}
	client := newAPIClient(cmd)
	cs, err := client.FetchCollectorStatus(agentID)
	switch {
	case err != nil:
		fmt.Println(style.Warn(fmt.Sprintf("Connection: unknown (%v)", err)))
	case cs == nil:
		fmt.Println(style.Warn("Connection: not yet seen by control plane"))
	default:
		fmt.Println(style.Success(fmt.Sprintf("Connection: %s", orUnknown(cs.Status))))
	}
}

// awsStatus reports an AWS-deployed collector's CloudFormation stack status
// plus its control-plane connection.
func awsStatus(cmd *cobra.Command, st *collector.State) error {
	return cloudStatus(cmd, st, "Stack", st.StackName, func() (string, error) {
		return stackStatus(st.StackName, st.Region)
	})
}

// helmStatus reports an in-cluster (Helm) collector. There is no container to
// inspect and no stack to describe -- the release belongs to the customer's
// cluster, which this CLI has no credentials for and deliberately does not ask
// for. What it can answer is the question that actually matters: has the control
// plane seen this agent.
//
// The runtime lines say plainly where to look instead of guessing, because a
// blank field reads as "broken" and an honest pointer does not.
func helmStatus(cmd *cobra.Command, st *collector.State) error {
	fmt.Printf("Agent:      %s\n", st.AgentID)
	fmt.Printf("Tenant:     %s\n", st.TenantID)
	fmt.Printf("Target:     cnpg — %s\n", st.TargetName)
	fmt.Printf("Config:     %s\n", st.ConfigPath)
	fmt.Printf("Release:    %s (namespace %s)\n", orUnknown(st.ReleaseName), orUnknown(st.ReleaseNamespace))
	fmt.Printf("Runtime:    in-cluster — inspect it with:\n")
	fmt.Printf("              kubectl --context <your-context> -n %s get pods -l app.kubernetes.io/name=dbg-collector\n",
		orUnknown(st.ReleaseNamespace))

	// The live answer. This is the whole reason state is written for a Helm
	// install: without it `dbg collector list` shows the collector while
	// `status` claims none is installed, and a customer reads that as a broken
	// CLI rather than an unsupported install path.
	printConnectionStatus(cmd, st.AgentID)
	return nil
}

// printWorkloadStatus recovers the monitored target from the installed config +
// keychain and prints whether the workload (pg_stat_statements) capability is
// satisfied. Entirely best-effort: any missing piece just omits the line.
func printWorkloadStatus(ctx context.Context, st *collector.State) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := collector.LoadConfig(st.ConfigPath)
	if err != nil || len(cfg.Component) == 0 {
		return
	}
	_, dbPassword, err := collector.LoadSecrets(st.AgentID)
	if err != nil {
		return
	}
	comp := cfg.Component[0]
	target := collector.Target{
		Host:      collector.DialHost(comp.Connect.Host), // host-side view
		Port:      comp.Connect.Port,
		Databases: comp.Connect.Databases,
		User:      comp.Auth.User,
		SSLMode:   comp.Connect.SSLMode,
	}
	// Bound the probe so status never hangs on an unreachable DB.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res := checkWorkload(ctx, buildDSN(target, dbPassword))
	switch res.Severity {
	case preflight.OK:
		fmt.Println(style.Success("Workload:   collecting (pg_stat_statements in the postgres maintenance DB)"))
	case preflight.Warn:
		fmt.Println(style.Warn(fmt.Sprintf("Workload:   unknown (%s)", res.Detail)))
	default:
		fmt.Println(style.Error(fmt.Sprintf("Workload:   NOT collecting -- %s", res.Detail)))
		for _, f := range res.Fix {
			fmt.Printf("            %s\n", f)
		}
	}
}

// --- list -----------------------------------------------------------------

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List all collectors registered to your tenant",
	RunE:  runList,
}

func runList(cmd *cobra.Command, _ []string) error {
	if _, err := requireAPIURL(cmd); err != nil {
		return err
	}
	if _, err := requireLogin(); err != nil {
		return err
	}
	client := newAPIClient(cmd)
	items, err := client.ListCollectors()
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Println("No collectors registered to your tenant.")
		return nil
	}

	// Note which agent is the one installed locally, if any.
	localAgent := ""
	if st, _ := collector.LoadState(); st != nil {
		localAgent = st.AgentID
	}

	fmt.Println(style.Info(fmt.Sprintf("%-38s  %-10s  %s", "AGENT ID", "STATUS", "DETAIL")))
	for _, it := range items {
		id := firstString(it, "agent_id", "id", "agentId")
		status := firstString(it, "status", "state", "connection_status")
		detail := firstString(it, "name", "hostname", "instance_id")
		marker := ""
		if id != "" && id == localAgent {
			marker = "  (this machine)"
		}
		fmt.Printf("%-38s  %-10s  %s%s\n", orUnknown(id), orUnknown(status), detail, marker)
	}
	return nil
}

// firstString returns the first non-empty string value among the given keys.
func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// --- encode-config --------------------------------------------------------

var encodeConfigCmd = &cobra.Command{
	Use:   "encode-config <config.toml>",
	Short: "Encode a collector config for the CloudFormation CollectorConfig parameter",
	Long: `Encode a collector.toml for the AWS CloudFormation template's CollectorConfig
parameter.

The console renders stack parameters as a single-line field, so the config is
base64-encoded. ` + "`dbg collector install --target aws`" + ` does this for you; run this only when
launching the template by hand:

    dbgorilla collector encode-config config.toml

Secrets belong in the ServerSecret / DbPassword parameters, not in the config.
Reference them from the config as ${DBG_SERVER_SECRET} and ${DBG_DB_PASSWORD}.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		raw, err := os.ReadFile(args[0])
		if err != nil {
			return fmt.Errorf("could not read %s: %w", args[0], err)
		}
		// Parse before encoding: a typo caught here beats a Fargate task that
		// crash-loops on a bad config after the stack has already deployed.
		if _, err := collector.ParseConfig(string(raw)); err != nil {
			return fmt.Errorf("%s is not a valid collector config: %w", args[0], err)
		}
		// Comments count against the parameter's 4096-byte budget but mean
		// nothing to the collector, so drop them and re-check the result parses.
		compact := collector.CompactConfig(string(raw))
		if _, err := collector.ParseConfig(compact); err != nil {
			return fmt.Errorf("%s changed meaning when comments were stripped (please report this): %w", args[0], err)
		}
		encoded, err := collector.EncodeConfig(compact)
		if err != nil {
			return err
		}
		fmt.Println(encoded)
		return nil
	},
}

// --- logs / lifecycle -----------------------------------------------------

var logsCmd = &cobra.Command{
	Use:   "logs",
	Short: "Show the collector's logs",
	RunE: func(cmd *cobra.Command, _ []string) error {
		st, err := requireRunnableState("logs")
		if err != nil {
			return err
		}
		follow, _ := cmd.Flags().GetBool("follow")
		if st.IsAWS() {
			return collector.TailLogs(collector.LogGroupFor(st.StackName), st.Region, follow)
		}
		if st.IsGCP() {
			return tailGcpLogs(st.Project, st.Region, st.DeploymentName, follow)
		}
		tail, _ := cmd.Flags().GetString("tail")
		return dockerRunner(st).Logs(follow, tail)
	},
}

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the stopped collector container",
	RunE: func(_ *cobra.Command, _ []string) error {
		st, err := requireRunnableState("start")
		if err != nil {
			return err
		}
		if st.IsAWS() {
			if err := collector.ScaleService(st.StackName, st.Region, 1); err != nil {
				return err
			}
		} else if st.IsGCP() {
			if err := scaleGcpMig(st.Project, st.Region, st.DeploymentName, 1); err != nil {
				return err
			}
		} else if err := dockerRunner(st).Start(); err != nil {
			return err
		}
		fmt.Println(style.Success("✓ Started"))
		return nil
	},
}

var stopCmd = &cobra.Command{
	Use:   "stop",
	Short: "Stop the collector container (identity is preserved)",
	RunE: func(_ *cobra.Command, _ []string) error {
		st, err := requireRunnableState("stop")
		if err != nil {
			return err
		}
		if st.IsAWS() {
			if err := collector.ScaleService(st.StackName, st.Region, 0); err != nil {
				return err
			}
		} else if st.IsGCP() {
			if err := scaleGcpMig(st.Project, st.Region, st.DeploymentName, 0); err != nil {
				return err
			}
		} else if err := dockerRunner(st).Stop(); err != nil {
			return err
		}
		fmt.Println(style.Success("✓ Stopped"))
		return nil
	},
}

var restartCmd = &cobra.Command{
	Use:   "restart",
	Short: "Restart the collector container",
	RunE: func(_ *cobra.Command, _ []string) error {
		st, err := requireRunnableState("restart")
		if err != nil {
			return err
		}
		if st.IsAWS() {
			if err := collector.RestartService(st.StackName, st.Region); err != nil {
				return err
			}
		} else if st.IsGCP() {
			if err := restartGcpMig(st.Project, st.Region, st.DeploymentName); err != nil {
				return err
			}
		} else if err := dockerRunner(st).Restart(); err != nil {
			return err
		}
		fmt.Println(style.Success("✓ Restarted"))
		return nil
	},
}

// --- upgrade --------------------------------------------------------------

var collectorUpgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Upgrade the collector to the newest (or a specified) version",
	RunE:  runCollectorUpgrade,
}

func runCollectorUpgrade(cmd *cobra.Command, _ []string) error {
	st, err := requireRunnableState("upgrade")
	if err != nil {
		return err
	}
	var image, imageSource string
	if st.IsAWS() || st.IsGCP() {
		image, imageSource, err = resolveImage(cmd)
	} else {
		image, imageSource, err = resolveDockerImage(cmd, newAPIClient(cmd))
	}
	if err != nil {
		return err
	}
	fmt.Printf("Collector image: %s (%s)\n", image, imageSource)

	if st.IsGCP() {
		return runUpgradeGCP(cmd, st, image)
	}

	// Resolve the tag to a digest BEFORE deciding whether to act. A tag can be
	// moved, so only a digest can be compared against what is running --
	// without this, a run could tear down a healthy container to install the
	// image it is already running. Costs a pull on a run that then declines to
	// do anything, which is the cheaper mistake.
	var target string
	if st.IsAWS() {
		// Over HTTP: the AWS path has no container runtime to pull with, and an
		// unresolved tag leaves CloudFormation with an unchanged parameter and
		// therefore nothing to do.
		pinned, err := pinImageRemote(image)
		if err != nil {
			return fmt.Errorf("cannot resolve %s to a fixed version: %w", image, err)
		}
		target = pinned
	} else {
		pinned, err := pinImage(image)
		if err != nil {
			return err
		}
		target = pinned
	}

	// The newest release can be older than what runs (a pre-release, or an
	// --image someone chose), and an --image can name an older version. Either
	// would roll the collector BACKWARDS and print a success message doing it.
	// Compare before touching anything.
	if done, err := checkUpgradeDirection(cmd, st.Image, target); done || err != nil {
		return err
	}
	fmt.Printf("Upgrading to %s...\n", target)

	if st.IsAWS() {
		if err := upgradeImage(st.StackName, st.Region, target); err != nil {
			return err
		}
		fmt.Println(style.Success("✓ Upgrade initiated; ECS is rolling the task. Check `dbg collector status`."))
		st.Image = target
	} else {
		pinned := target
		runner := dockerRunner(st)
		runner.Image = pinned
		_ = runner.Remove()
		if err := runContainer(runner); err != nil {
			return err
		}
		fmt.Println(style.Success(fmt.Sprintf("✓ Upgraded to %s", pinned)))
		st.Image = pinned
	}

	if err := collector.SaveState(st); err != nil {
		fmt.Println(style.Warn(fmt.Sprintf("⚠  upgraded, but could not update stored state: %v", err)))
	}
	return nil
}

// checkUpgradeDirection decides whether an upgrade should go ahead, given what
// the collector is running now and what this run resolved.
//
// done=true means there is nothing to do and the command should exit cleanly;
// a non-nil error means the upgrade was refused. Both leave the running
// collector untouched.
//
// The rule: never move a collector backwards without being told to. An
// unrecognisable pair (a different repository, a digest-only reference, a tag
// like "latest" or a commit sha) is NOT refused — that would block every
// legitimate upgrade to a custom or locally-built image.
func checkUpgradeDirection(cmd *cobra.Command, current, target string) (done bool, err error) {
	cmp, ok := collector.CompareImages(current, target)
	if !ok {
		return false, nil // cannot tell; proceed as before
	}
	if cmp == 0 {
		// Rebuilding the container to install what is already running is pure
		// downtime for no change.
		fmt.Println(style.Success(fmt.Sprintf("✓ Already on %s — nothing to upgrade.", target)))
		return true, nil
	}
	if cmp > 0 {
		return false, nil // a real upgrade
	}
	if allow, _ := cmd.Flags().GetBool("allow-downgrade"); allow {
		fmt.Println(style.Warn(fmt.Sprintf(
			"⚠  Downgrading from %s to %s because --allow-downgrade was passed.", current, target)))
		return false, nil
	}
	return false, fmt.Errorf(
		"refusing to downgrade the collector.\n"+
			"  Running: %s\n"+
			"  This upgrade would install: %s\n\n"+
			"  To pick the version yourself, pass --image <repo>:<version>.\n"+
			"  To install the older version anyway, pass --allow-downgrade",
		current, target)
}

// --- uninstall ------------------------------------------------------------

var uninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Stop the collector and deprovision its identity",
	RunE:  runUninstall,
}

// releaseCollectorSecurityGroup removes the security group the install created
// for a VPC-resident collector. A group that already existed is left alone.
//
// EC2 refuses while the task's network interface still holds the group, so
// the release retries for a bounded time. If the group is still in use after
// that, the command that finishes the job is printed.
func releaseCollectorSecurityGroup(ctx context.Context, st *collector.State) bool {
	if !st.CollectorSecurityGroupCreated || st.CollectorSecurityGroupID == "" {
		return true
	}
	err := releaseCollectorSG(ctx, st.Region, st.CollectorSecurityGroupID)
	if err == nil {
		fmt.Println(style.Success(fmt.Sprintf("✓ Collector security group %s removed", st.CollectorSecurityGroupID)))
		return true
	}
	fmt.Println(style.Warn(fmt.Sprintf("⚠  The collector security group %s could not be removed yet: %v",
		st.CollectorSecurityGroupID, err)))
	fmt.Printf("   Once the stack has finished deleting, remove it with:\n"+
		"     aws ec2 delete-security-group --group-id %s --region %s\n",
		st.CollectorSecurityGroupID, st.Region)
	return false
}

func runUninstall(cmd *cobra.Command, _ []string) error {
	st, err := collector.LoadState()
	if err != nil {
		return err
	}
	if st == nil {
		fmt.Println(style.Warn("No collector installed."))
		return nil
	}
	if st.PendingNetworkCleanup {
		return finishNetworkCleanup(cmd, st)
	}
	if !confirm(cmd, fmt.Sprintf("Remove collector %s and deprovision its identity?", st.AgentID)) {
		return errors.New("aborted")
	}

	// Remove the runtime (an in-cluster release is the operator's to remove);
	// the identity is deprovisioned below either way.
	networkLeft := false
	if st.IsHelm() {
		fmt.Println(style.Warn("⚠  This collector runs in your cluster and this CLI cannot remove it. Run:"))
		fmt.Printf("     helm uninstall %s --namespace %s\n",
			orUnknown(st.ReleaseName), orUnknown(st.ReleaseNamespace))
		fmt.Println("   Its identity is deprovisioned below either way, so the release will stop being accepted.")
	} else if st.IsAWS() {
		networkLeft = !teardownAWS(cmd.Context(), st)
	} else if st.IsGCP() {
		// Infrastructure Manager answers only once the resources are destroyed.
		err := withSpinner("Deleting the deployment…", func() error {
			return deleteGcpDeployment(st.Project, st.Region, st.DeploymentName)
		})
		if errors.Is(err, errInterrupted) {
			return fmt.Errorf("%w: the deployment may still be deleting and the identity was NOT deprovisioned. "+
				"Check `dbg collector status`, then run `dbg collector uninstall` again", err)
		}
		if err != nil {
			fmt.Println(style.Warn(fmt.Sprintf("⚠  %v (delete deployment %s from the console)", err, st.DeploymentName)))
		} else {
			fmt.Println(style.Success(fmt.Sprintf("✓ Deployment %s deleted", st.DeploymentName)))
			// The CLI owns the deployment's Secret Manager secrets (the
			// template only reads them); remove them once nothing does.
			deleteGcpSecretsOrWarn(st.Project, st.DeploymentName)
		}
	} else {
		runner := collector.Runner{Name: st.ContainerName}
		if err := runner.Remove(); err != nil {
			fmt.Println(style.Warn(fmt.Sprintf("⚠  could not remove container: %v", err)))
		} else {
			fmt.Println(style.Success("✓ Container removed"))
		}
	}

	// An Instaclustr install's firewall rule needs the provisioning key this
	// CLI deliberately never stores, so removal is the user's step — but a
	// silent orphan (the machine's IP allowlisted forever) is not acceptable.
	if st.InstaclustrClusterID != "" {
		switch {
		case st.CollectorSecurityGroupID != "":
			// A VPC-resident collector was allowlisted by security group, so
			// there is no address left behind — but the entry still grants
			// whatever now occupies that security group.
			fmt.Println(style.Warn(fmt.Sprintf(
				"⚠  The Instaclustr cluster's firewall still allows security group %s.", st.CollectorSecurityGroupID)))
		case st.IsAWS() || st.IsGCP():
			fmt.Println(style.Warn("⚠  The Instaclustr cluster's firewall still allows the collector's egress IP."))
		default:
			fmt.Println(style.Warn("⚠  The Instaclustr cluster's firewall still allows this machine's IP."))
		}
		switch {
		case st.SecurityGroupRuleID != "":
			fmt.Printf("   Remove rule %s on the cluster's Firewall Rules page (or via the API).\n", st.SecurityGroupRuleID)
		case st.FirewallRuleID != "":
			fmt.Printf("   Remove rule %s on the cluster's Firewall Rules page (or via the API).\n", st.FirewallRuleID)
		default:
			fmt.Println("   Review the cluster's Firewall Rules page and remove the entry if no longer wanted.")
		}
	}

	// Deprovision the identity on the backend.
	deprovisioned := false
	if _, err := requireLogin(); err == nil {
		client := newAPIClient(cmd)
		if err := client.DeleteCollector(st.AgentID); err != nil {
			fmt.Println(style.Warn(fmt.Sprintf("⚠  could not deprovision identity: %v", err)))
		} else {
			fmt.Println(style.Success("✓ Identity deprovisioned"))
			deprovisioned = true
		}
	} else {
		fmt.Println(style.Warn("⚠  not logged in; cannot deprovision the identity."))
	}

	// Keep local state if deprovision did not succeed, so the user can retry
	// after re-logging in rather than orphaning the identity.
	if !deprovisioned {
		fmt.Println()
		fmt.Printf("The container was removed, but identity %s is still provisioned.\n", st.AgentID)
		fmt.Println("Run `dbg login`, then `dbg collector uninstall` again to deprovision it.")
		return nil
	}

	// Clear local secrets, env-file, config, state.
	collector.ClearSecrets(st.AgentID)
	_ = os.Remove(st.EnvFilePath)
	_ = os.Remove(st.ConfigPath)
	if networkLeft {
		// Keep a record of what is left so a re-run of uninstall finishes it.
		keepNetworkCleanupRecord(st)
	} else {
		_ = collector.RemoveState()
	}
	fmt.Println(style.Success("✓ Local config and secrets cleared"))
	return nil
}

// teardownAWS deletes the stack, waits for it to go, then removes the
// collector's database rules and its security group. EC2 will not delete a
// group another group's rule still names, nor one a task still holds. It
// reports whether the group and rules are gone.
func teardownAWS(ctx context.Context, st *collector.State) bool {
	if err := deleteStackWithSpinner(st.StackName, st.Region); err != nil {
		fmt.Println(style.Warn(fmt.Sprintf("⚠  %v", err)))
	} else {
		fmt.Println(style.Success(fmt.Sprintf("✓ Stack %s deleted", st.StackName)))
	}
	rulesGone := releaseOwnNetworkOrWarn(ctx, st.Region, collector.CollectorNetwork{Rules: st.DBIngressRules})
	if !rulesGone {
		// The group cannot go while a rule still names it.
		return false
	}
	return releaseCollectorSecurityGroup(ctx, st)
}

// finishNetworkCleanup is uninstall for a record kept only because the
// collector's security group or database rules outlived it: the identity is
// already deprovisioned, so only the network is retried.
func finishNetworkCleanup(cmd *cobra.Command, st *collector.State) error {
	fmt.Printf("Collector %s is gone; removing the security group and rules it left behind.\n", st.AgentID)
	if !teardownAWS(cmd.Context(), st) {
		return errors.New("the collector's security group or database rules could not be removed yet; " +
			"run `dbg collector uninstall` again in a few minutes")
	}
	_ = collector.RemoveState()
	return nil
}

// --- helpers --------------------------------------------------------------

func requireState() (*collector.State, error) {
	st, err := collector.LoadState()
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, errors.New("no collector installed. Run: dbg collector install")
	}
	return st, nil
}

// requireRunnableState is requireState for the lifecycle verbs that drive a
// runtime this CLI started -- logs, start, stop, restart, upgrade.
//
// An in-cluster release is not one of those. Falling through would run the
// Docker path against an empty container name, so the command would fail with a
// Docker error about a collector that is running perfectly well in Kubernetes.
// Naming the equivalent kubectl/helm command is the useful answer; `status` and
// `uninstall` deliberately still accept a Helm collector.
func requireRunnableState(verb string) (*collector.State, error) {
	st, err := requireState()
	if err != nil {
		return nil, err
	}
	if st.IsHelm() {
		return nil, fmt.Errorf("this collector runs in your cluster as Helm release %q, so `dbg collector %s` does not drive it.\n"+
			"  logs:            kubectl --context <your-context> -n %s logs -l app.kubernetes.io/name=dbg-collector\n"+
			"  stop / start:    kubectl --context <your-context> -n %s scale deploy/%s --replicas=0 (or 1)\n"+
			"  upgrade:         helm upgrade %s %s --namespace %s --reuse-values\n"+
			"`dbg collector status` and `dbg collector uninstall` do work here",
			orUnknown(st.ReleaseName), verb,
			orUnknown(st.ReleaseNamespace), orUnknown(st.ReleaseNamespace), orUnknown(st.ReleaseName),
			orUnknown(st.ReleaseName), collector.DefaultChartRef, orUnknown(st.ReleaseNamespace))
	}
	return st, nil
}

func dockerRunner(st *collector.State) collector.Runner {
	return collector.Runner{
		Name:        st.ContainerName,
		Image:       st.Image,
		ConfigPath:  st.ConfigPath,
		EnvFilePath: st.EnvFilePath,
		CACertPath:  st.CACertPath,
	}
}

// runnerFromState loads the collector's saved state and hydrates a docker Runner
// from it (errors when no collector is installed). A thin composition of
// requireState + dockerRunner, kept as the convention for docker-only callers.
func runnerFromState() (collector.Runner, error) {
	st, err := requireState()
	if err != nil {
		return collector.Runner{}, err
	}
	return dockerRunner(st), nil
}

// buildDSN constructs a libpq URL for the preflight connection from the host's
// perspective (the original host, not the container rewrite). Uses the first
// configured database, or "postgres" when monitoring all databases.
func buildDSN(t collector.Target, password string) string {
	db := "postgres"
	if len(t.Databases) > 0 {
		db = t.Databases[0]
	}
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(t.User, password),
		Host:   net.JoinHostPort(t.Host, strconv.Itoa(t.Port)),
		Path:   "/" + db,
	}
	q := url.Values{}
	if t.SSLMode != "" {
		q.Set("sslmode", t.SSLMode)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// printPreflight renders a preflight report with severity markers + fixes.
func printPreflight(rep preflight.Report) {
	for _, r := range rep.Results {
		mark := style.Success("✓")
		switch r.Severity {
		case preflight.Warn:
			mark = style.Warn("⚠")
		case preflight.Fail:
			mark = style.Error("✗")
		}
		fmt.Printf("%s %s — %s\n", mark, r.Name, r.Detail)
		for _, f := range r.Fix {
			fmt.Printf("    %s\n", f)
		}
	}
}

// hostCABundles are where Linux distros keep the system CA bundle.
var hostCABundles = []string{
	"/etc/ssl/certs/ca-certificates.crt", // Debian, Ubuntu, Alpine
	"/etc/pki/tls/certs/ca-bundle.crt",   // RHEL, Fedora
}

// requestedCACert is --ca-cert, or else the CA the CLI trusts for this
// deployment, since the collector talks to the same hosts. A self-hosted
// deployment with neither gets the host's CA bundle, which is usually where
// an internal CA has already been installed.
func requestedCACert(cmd *cobra.Command) string {
	if p, _ := cmd.Flags().GetString("ca-cert"); p != "" {
		return p
	}
	flagURL, _ := cmd.Flags().GetString("api-url")
	apiURL, _ := config.ResolveAPIURL(flagURL)
	if p := config.ResolveCACert(apiURL); p != "" {
		return p
	}
	if isDefaultDeployment(apiURL) {
		return ""
	}
	return hostCABundle()
}

// hostCABundle resolves symlinks so the bind mount gets the file itself.
func hostCABundle() string {
	for _, p := range hostCABundles {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return real
		}
	}
	return ""
}

// isDefaultDeployment compares parsed hosts, not strings: a substring test
// calls "https://evil.example/?ref=dbgorilla.com" production.
func isDefaultDeployment(apiURL string) bool {
	prod, perr := url.Parse(config.DefaultAPIURL)
	got, gerr := url.Parse(apiURL)
	return perr == nil && gerr == nil && got.Hostname() == prod.Hostname()
}

// resolveCACert validates the CA from requestedCACert and returns an absolute
// path (or "").
func resolveCACert(cmd *cobra.Command) (string, error) {
	p := requestedCACert(cmd)
	if p == "" {
		return "", nil
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("--ca-cert: %w", err)
	}
	if _, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("--ca-cert: %w", err)
	}
	return abs, nil
}

// resolveImage picks the collector image to deploy, and says why. An explicit
// --image wins. Otherwise it is the newest collector release, resolved now and
// named by its exact version, so the deployed collector cannot change version
// when it restarts.
//
// A failed lookup is an error, not a fallback to the moving tag: deploying that
// would hand the customer a collector that upgrades itself on restart.
func resolveImage(cmd *cobra.Command) (image, source string, err error) {
	if cmd.Flags().Changed("image") {
		v, _ := cmd.Flags().GetString("image")
		if strings.TrimSpace(v) == "" {
			return "", "", fmt.Errorf("--image is empty. Pass an image such as --image %s:<version>", collector.ImageRepo)
		}
		return v, "--image override", nil
	}
	if v, _ := cmd.Flags().GetString("image-source"); v == config.ImageSourceDeployment {
		return "", "", errors.New("--image-source deployment works only for a collector that runs in Docker; this one pulls its image from a registry")
	}
	image, version, err := latestCollectorRelease()
	if err != nil {
		return "", "", fmt.Errorf("could not find the newest collector release: %w\n"+
			"  Check this machine can reach %s, or pass the version to install: --image %s:<version>",
			err, collector.ImageRepo, collector.ImageRepo)
	}
	return image, "collector " + version + ", latest release", nil
}

// imageSourceFor is --image-source, else the image source saved for this
// deployment, else auto.
func imageSourceFor(cmd *cobra.Command) (string, error) {
	src, _ := cmd.Flags().GetString("image-source")
	if src == "" {
		flagURL, _ := cmd.Flags().GetString("api-url")
		apiURL, _ := config.ResolveAPIURL(flagURL)
		src = config.ResolveImageSource(apiURL)
	}
	if src == "" {
		return config.ImageSourceAuto, nil
	}
	if !slices.Contains(config.ImageSources, src) {
		return "", fmt.Errorf("invalid image-source %q (expected: %s)", src, strings.Join(config.ImageSources, ", "))
	}
	return src, nil
}

// resolveDockerImage is resolveImage for a local Docker collector, but it
// tries the image the deployment serves before the registry, as the image
// source allows. A served image that fails to load is an error, not a
// fallback: that host likely can't reach the registry anyway.
func resolveDockerImage(cmd *cobra.Command, client *api.Client) (image, source string, err error) {
	if cmd.Flags().Changed("image") {
		return resolveImage(cmd)
	}
	src, err := imageSourceFor(cmd)
	if err != nil {
		return "", "", err
	}
	if src == config.ImageSourceRegistry {
		return resolveImage(cmd)
	}
	id, tag, err := serveImage(cmd.Context(), client)
	switch {
	case src == config.ImageSourceDeployment && (errors.Is(err, api.ErrNotServed) || errors.Is(err, api.ErrUnavailable)):
		return "", "", fmt.Errorf("image-source is deployment, and the collector image this deployment serves isn't available (%w)\n"+
			"  To use the public registry instead: --image-source registry, or dbg config set image-source auto", err)
	case errors.Is(err, api.ErrNotServed):
		return resolveImage(cmd)
	case errors.Is(err, api.ErrUnavailable):
		fmt.Println(style.Warn(fmt.Sprintf("Couldn't get the collector image this deployment serves (%v). Using the registry instead.", err)))
		return resolveImage(cmd)
	case err != nil:
		return "", "", fmt.Errorf("loading the collector image this deployment serves: %w\n"+
			"  To use a registry instead, pass --image %s:<version>", err, collector.ImageRepo)
	}
	if tag == "" {
		tag = "untagged image"
	}
	return id, tag + ", served by this deployment", nil
}

// loadServedImage downloads the deployment's collector image into Docker.
func loadServedImage(ctx context.Context, client *api.Client) (id, tag string, err error) {
	if ctx == nil { // a command run without Execute, as in tests
		ctx = context.Background()
	}
	body, err := client.OpenDownload(ctx, collector.ServedImagePath())
	if err != nil {
		return "", "", err
	}
	defer func() { _ = body.Close() }()
	fmt.Println(style.Info("Loading the collector image this deployment serves..."))
	return collector.LoadImage(body)
}

// endpointsFromFlags reads the optional endpoint overrides. Empty values fall
// back to the collector's built-in production defaults. (Phase 2 replaces these
// flags with values from the deployment's .well-known discovery doc.)
func endpointsFromFlags(cmd *cobra.Command) collector.Endpoints {
	otlp, _ := cmd.Flags().GetString("otlp-url")
	opamp, _ := cmd.Flags().GetString("opamp-url")
	return collector.Endpoints{
		AuthBaseURL: authURLFlag(cmd),
		// Same port defaulting as endpointsFor. The exporter needs an explicit
		// host:port and fails on a bare host, so a flag value has to be treated
		// identically whichever path rendered it -- otherwise the config a
		// provisioning run produces and the config a flags-only run produces
		// differ from the same input, and only one of them starts.
		OtlpBaseURL:  withDefaultPort(otlp),
		OpampBaseURL: opamp,
	}
}

// authURLFlag returns the auth host override, preferring --auth-url and falling
// back to the deprecated --keycloak-url so existing scripts keep working.
func authURLFlag(cmd *cobra.Command) string {
	if v, _ := cmd.Flags().GetString("auth-url"); v != "" {
		return v
	}
	v, _ := cmd.Flags().GetString("keycloak-url")
	return v
}

// endpointsFor resolves the collector endpoints: start from the mint response
// (backend supplies these for non-prod deployments), then let any explicit
// --*-url flag override. Empty fields fall back to the collector's prod
// defaults.
func endpointsFor(creds *api.CollectorCredentials, cmd *cobra.Command) collector.Endpoints {
	e := collector.Endpoints{
		AuthBaseURL:  creds.AuthHost(),
		OtlpBaseURL:  creds.OtlpBaseURL,
		OpampBaseURL: creds.OpampBaseURL,
	}
	if v := authURLFlag(cmd); v != "" {
		e.AuthBaseURL = v
	}
	if v, _ := cmd.Flags().GetString("otlp-url"); v != "" {
		e.OtlpBaseURL = v
	}
	if v, _ := cmd.Flags().GetString("opamp-url"); v != "" {
		e.OpampBaseURL = v
	}
	// The OTLP exporter needs an explicit host:port; a bare "https://host"
	// (no port) makes otelcol fail with "missing port in address". Default to
	// the scheme's standard port when the endpoint omits one.
	e.OtlpBaseURL = withDefaultPort(e.OtlpBaseURL)
	warnIfFallingBackToProd(e, cmd)
	return e
}

// warnIfFallingBackToProd says so when an endpoint is left to the collector's built-in defaults
// while the install is pointed somewhere that is plainly not production.
//
// Those defaults are the production control plane. A deployment that advertises its own endpoints
// overrides them, which every production install does — but a self-hosted deployment that
// advertises none leaves the collector dialling production with a credential minted elsewhere.
// That fails with a bare 401 from a host the operator never named, and nothing in the install
// output mentions it.
func warnIfFallingBackToProd(e collector.Endpoints, cmd *cobra.Command) {
	apiURL, _ := cmd.Flags().GetString("api-url")
	if apiURL == "" {
		return // unset, and therefore the production deployment by default
	}
	if isDefaultDeployment(apiURL) {
		return
	}
	var missing []string
	if e.OpampBaseURL == "" {
		missing = append(missing, "--opamp-url")
	}
	if e.OtlpBaseURL == "" {
		missing = append(missing, "--otlp-url")
	}
	if len(missing) == 0 {
		return
	}
	fmt.Println(style.Warn(fmt.Sprintf(
		"⚠  %s advertises no %s endpoint, so the collector will use its built-in default — the "+
			"PRODUCTION control plane. Pass %s to point it at this deployment.",
		apiURL, strings.Join(missing, " / "), strings.Join(missing, " and "))))
}

// withDefaultPort adds the scheme's standard port to a URL whose host omits one.
// Leaves the value untouched if it already has a port, is empty, or is unparseable.
func withDefaultPort(raw string) string {
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Port() != "" {
		return raw
	}
	switch u.Scheme {
	case "https":
		u.Host += ":443"
	case "http":
		u.Host += ":80"
	default:
		return raw
	}
	return u.String()
}

// isLocalDatabase reports whether a host is this machine. Loopback names plus
// the Docker host alias, which is what a loopback target becomes for the
// containerized collector. Only these may have TLS dropped automatically.
func isLocalDatabase(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.Trim(h, "[]")
	return collector.IsLoopback(h) || h == collector.DockerHostInternal
}

// probeTLSSupport runs the capability probe with a bound timeout. A nil
// command context (tests, or a command invoked outside Execute) is tolerated.
func probeTLSSupport(cmd *cobra.Command, target collector.Target, password string) preflight.TLSSupport {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// The probe is a courtesy, not a gate: bound it so an unresponsive host
	// delays the install by seconds rather than hanging it.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return probeTLS(ctx, preflight.ProbeTLSDSN(buildDSN(target, password)))
}

// previewTLSMode applies the dry run's share of the TLS decision: the safe,
// automatic loopback case, and a note for the case that would need consent. It
// never prompts and never changes anything outside target.
func previewTLSMode(cmd *cobra.Command, target *collector.Target) {
	if cmd.Flags().Changed("ssl-mode") {
		return
	}
	if probeTLSSupport(cmd, *target, "") != preflight.TLSUnsupported {
		return
	}
	if isLocalDatabase(target.Host) {
		fmt.Println(style.Warn(fmt.Sprintf(
			"⚠  %s does not accept TLS connections; it is on this machine, so the install would use ssl_mode=disable.",
			target.HostDial())))
		target.SSLMode = "disable"
		return
	}
	fmt.Println(style.Warn(fmt.Sprintf(
		"⚠  %s does not accept TLS connections and is not on this machine.", target.HostDial())))
	fmt.Println("   The real install would stop and ask you to confirm sending credentials")
	fmt.Println("   in clear text, or to pass --ssl-mode explicitly.")
}

// resolveTLSMode settles the connection's TLS mode by asking the server what it
// supports, rather than making the user discover a flag.
//
// The rule that governs it: never silently drop TLS for a database that is not
// on this machine. Auto-selecting no-TLS for loopback is safe -- the traffic
// never leaves the host. For any other host, no-TLS means the collector's
// queries and the database password cross a network in the clear, so it takes
// an explicit choice. Negotiating that away because the far end said "no TLS"
// is the shape of a downgrade attack.
//
// An explicit --ssl-mode is always honored and skips probing entirely.
func resolveTLSMode(cmd *cobra.Command, target *collector.Target, password string) error {
	if cmd.Flags().Changed("ssl-mode") {
		return nil // the user chose; nothing to infer
	}

	support := probeTLSSupport(cmd, *target, password)
	if support != preflight.TLSUnsupported {
		// Supported, or undeterminable. Keep the secure default and let the
		// real preflight report anything genuinely wrong.
		return nil
	}

	if isLocalDatabase(target.Host) {
		fmt.Println(style.Warn(fmt.Sprintf("⚠  %s does not accept TLS connections.", target.HostDial())))
		fmt.Println("   It is on this machine, so the connection never leaves it — continuing without TLS.")
		fmt.Println("   Pass --ssl-mode explicitly to choose for yourself.")
		target.SSLMode = "disable"
		return nil
	}

	// Remote and refusing TLS: state what was observed, then require a choice.
	fmt.Println(style.Warn(fmt.Sprintf("⚠  %s does not accept TLS connections, and it is not on this machine.", target.HostDial())))
	fmt.Println("   Without TLS the collector's queries and the database password cross")
	fmt.Println("   the network in clear text, readable by anything in between.")
	fmt.Println("   Nothing has been provisioned yet.")

	if !interactiveSelectable(cmd) {
		// Deterministic for CI: never auto-downgrade, including under --yes.
		return fmt.Errorf(
			"refusing to connect to %s without TLS on an unattended run.\n"+
				"  If clear text is genuinely what you want, say so explicitly: --ssl-mode disable\n"+
				"  If the database should have TLS, check the host and port first",
			target.HostDial())
	}
	if !promptYesNo("Connect to this remote database without TLS?", false) {
		return fmt.Errorf("aborted: %s refuses TLS and connecting without it was declined", target.HostDial())
	}
	target.SSLMode = "disable"
	return nil
}

func resolveTarget(cmd *cobra.Command) (collector.Target, error) {
	host, _ := cmd.Flags().GetString("db-host")
	port, _ := cmd.Flags().GetInt("db-port")
	user, _ := cmd.Flags().GetString("db-user")
	name, _ := cmd.Flags().GetString("name")
	sslMode, _ := cmd.Flags().GetString("ssl-mode")
	dbList, _ := cmd.Flags().GetString("db-name")

	if user == "" {
		user = prompt("Read-only database user", "")
	}
	if user == "" {
		return collector.Target{}, errors.New("a database user is required")
	}
	if name == "" {
		name = prompt("Name for this target", user)
	}

	var databases []string
	for _, d := range strings.Split(dbList, ",") {
		if s := strings.TrimSpace(d); s != "" {
			databases = append(databases, s)
		}
	}

	return collector.Target{
		Name:      name,
		Host:      host,
		Port:      port,
		Databases: databases,
		User:      user,
		SSLMode:   sslMode,
		Commands:  flagCommands(cmd, "postgres"),
	}, nil
}

func resolveDBPassword(cmd *cobra.Command) (string, error) {
	if p, _ := cmd.Flags().GetString("db-password"); p != "" {
		return p, nil
	}
	if p := os.Getenv(collector.DBPasswordEnv); p != "" {
		return p, nil
	}
	fmt.Print("Database password: ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return "", fmt.Errorf("cannot read password: %w", err)
	}
	pw := strings.TrimSpace(string(b))
	if pw == "" {
		return "", errors.New("a database password is required")
	}
	return pw, nil
}

// errNotPostgres is returned when the target answers but is not PostgreSQL.
// The installer only sets up PostgreSQL collectors; other engines take
// credentials from the app and a hand-written collector.toml.
func errNotPostgres(addr string) error {
	return fmt.Errorf("%s is not a PostgreSQL server.\n"+
		"  `dbg collector install --target docker` sets up PostgreSQL collectors only. Nothing has been provisioned.\n"+
		"  For Cassandra or another database: in DBGorilla open Admin > Collectors, click\n"+
		"  \"Create credentials\" under \"Deploy with your infrastructure as code\", and follow\n"+
		"  the guide for your database at https://www.dbgorilla.com/docs/connect/", addr)
}

// checkTargetIsPostgres is the installer's first look at the database: is
// anything listening, and is it PostgreSQL. An unreachable database only
// warns, because it may be started later; a reachable one that answers like
// something other than PostgreSQL stops the install unless --force is set.
func checkTargetIsPostgres(cmd *cobra.Command, addr string) error {
	if err := checkReachable(addr); err != nil {
		fmt.Println(style.Warn(fmt.Sprintf("⚠  %s", err)))
		if !confirm(cmd, "Continue anyway?") {
			return errors.New("aborted")
		}
		return nil
	}
	fmt.Println(style.Success(fmt.Sprintf("✓ Database reachable at %s", addr)))
	return requirePostgres(cmd, addr)
}

// requirePostgres checks that the target speaks PostgreSQL, before any
// identity is minted.
//
//   - A definite foreign reply stops the install; --force carries on with a
//     warning, as it does for other preflight failures.
//   - A connection closed without a reply is ambiguous (a server that is not
//     PostgreSQL, or a proxy/port-forward that could not reach the database),
//     so it warns and asks, like an unreachable database; --yes or --force
//     carries on.
//   - An inconclusive probe carries on silently.
func requirePostgres(cmd *cobra.Command, addr string) error {
	force, _ := cmd.Flags().GetBool("force")
	switch preflight.ProbePostgres(addr, 3*time.Second) {
	case preflight.SpeaksOther:
		if !force {
			return errNotPostgres(addr)
		}
		fmt.Println(style.Warn(fmt.Sprintf("⚠  %s does not answer like PostgreSQL. Continuing anyway (--force).", addr)))
	case preflight.SpeaksClosed:
		fmt.Println(style.Warn(warnClosedOnProbe(addr)))
		if !force && !confirm(cmd, "Continue anyway?") {
			return errors.New("aborted")
		}
	}
	return nil
}

// warnClosedOnProbe names both causes of a connection closed on the
// SSLRequest, since the probe cannot tell them apart.
func warnClosedOnProbe(addr string) string {
	return fmt.Sprintf("⚠  %s accepted the connection but closed it without answering PostgreSQL's SSL request.\n"+
		"   Either it is not a PostgreSQL server, or a proxy or port-forward in front of it\n"+
		"   (docker-proxy, ssh -L, kubectl port-forward, Cloud SQL Auth Proxy) could not reach the database,\n"+
		"   or PostgreSQL is still starting.\n"+
		"   `dbg collector install --target docker` sets up PostgreSQL collectors only. For Cassandra or\n"+
		"   another database: in DBGorilla open Admin > Collectors, click \"Create credentials\" under\n"+
		"   \"Deploy with your infrastructure as code\", and follow the guide at https://www.dbgorilla.com/docs/connect/", addr)
}

// checkReachable does a quick TCP dial so the most common local-dev failure
// (DB not running / wrong port) is caught before we provision anything.
func checkReachable(addr string) error {
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return fmt.Errorf("cannot reach database at %s: %v\n   Check the host/port, that Postgres is running, and that it accepts TCP connections", addr, err)
	}
	_ = conn.Close()
	return nil
}

// errCollectorCrashLooping ends the install non-zero once the container has
// been shown to be restart-looping. The diagnosis is already printed.
var errCollectorCrashLooping = errors.New("collector container is not staying up")

// crashLooping watches the container briefly after start and reports whether it
// is restart-looping rather than running. It prints the diagnosis (including
// the container's own error lines) and returns true.
//
// Without this the install printed a green "Container started" over a container
// that was dying every two seconds, then blamed the control plane -- and
// suggested a private CA, which is the wrong fix for a crash on boot.
func crashLooping(runner collector.Runner) bool {
	// Two samples a few seconds apart: a restart loop shows either an explicit
	// "restarting" state or a RestartCount that has moved.
	state, restarts, err := containerHealth(runner)
	if err != nil {
		return false // cannot tell; stay quiet rather than cry wolf
	}
	if state != "restarting" && restarts == 0 {
		time.Sleep(4 * time.Second)
		state, restarts, err = containerHealth(runner)
		if err != nil {
			return false
		}
	}
	if state != "restarting" && restarts == 0 {
		return false
	}

	fmt.Println()
	fmt.Println(style.Error(fmt.Sprintf(
		"✗ The collector container is not staying up (docker state: %s, restarts: %d).", state, restarts)))
	if logs := containerRecentLogs(runner, 15); logs != "" {
		fmt.Println()
		fmt.Println("   Its last output:")
		for _, line := range strings.Split(logs, "\n") {
			fmt.Printf("     %s\n", line)
		}
	}
	fmt.Println()
	fmt.Println("   This is a startup failure, not a connection problem. Common causes:")
	fmt.Println("     - the config file could not be read inside the container; on Docker Desktop,")
	fmt.Println("       Colima or Rancher Desktop the config directory must be a shared path, or")
	fmt.Println("       the bind mount silently becomes an empty directory")
	fmt.Println("     - the image cannot run on this architecture")
	fmt.Println()
	fmt.Println("   Inspect with: dbg collector logs")
	return true
}

// verifyConnection polls the control plane briefly for the collector to come
// online. Non-fatal: a slow first connect is normal.
func verifyConnection(client *api.Client, agentID, caCert string) {
	fmt.Print(style.Info("Verifying connection"))
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		fmt.Print(".")
		cs, err := client.FetchCollectorStatus(agentID)
		if err == nil && cs != nil && isConnected(cs.Status) {
			fmt.Println()
			fmt.Println(style.Success(fmt.Sprintf("✓ Collector connected (%s)", cs.Status)))
			return
		}
		time.Sleep(3 * time.Second)
	}
	fmt.Println()
	fmt.Println(style.Warn("⚠  Not connected yet — this can take a moment on first start."))
	fmt.Println("   Check `dbg collector status` and `dbg collector logs -f`.")
	if caCert == "" {
		fmt.Println("   If your deployment uses an internal/private CA, re-run with")
		fmt.Println("   --ca-cert /path/to/ca.pem so the collector trusts its endpoints.")
	}
}

func isConnected(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "connected", "online", "ready", "ok":
		return true
	}
	return false
}

func prompt(label, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", label, def)
	} else {
		fmt.Printf("%s: ", label)
	}
	r := bufio.NewReader(os.Stdin)
	line, _ := r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func confirm(cmd *cobra.Command, question string) bool {
	if yes, _ := cmd.Flags().GetBool("yes"); yes {
		return true
	}
	if interactiveTerminal() {
		return promptYesNo(question, false)
	}
	fmt.Printf("%s [y/N]: ", question)
	r := bufio.NewReader(os.Stdin)
	line, _ := r.ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y")
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
