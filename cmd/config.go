package cmd

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dbgorilla/dbgorilla-cli/internal/config"
	"github.com/dbgorilla/dbgorilla-cli/internal/httpx"
	"github.com/dbgorilla/dbgorilla-cli/internal/style"
	"github.com/spf13/cobra"
)

func init() {
	configCmd.AddCommand(configSetCmd)
	configCmd.AddCommand(configGetCmd)
	configCmd.AddCommand(configUnsetCmd)
	rootCmd.AddCommand(configCmd)
}

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage CLI configuration",
	Long: `Get/set persistent CLI configuration in $XDG_CONFIG_HOME/dbgorilla/cli.toml
(defaults to ~/.config/dbgorilla/cli.toml).

Supported keys:
  api-url    The DBGorilla deployment URL.
  insecure   Whether to skip TLS verification. Persisted automatically
             when --insecure is passed to ` + "`dbgorilla login`" + `.
  ca-cert    A PEM file of extra certificate authorities to trust, for a
             deployment whose certificate comes from a private authority.
             Also read from DBGORILLA_CA_CERT. The collector container
             trusts it too.
  image-source
             Where a Docker collector's image comes from: auto (the
             image the deployment serves, else the public registry),
             deployment (only the deployment's, never the internet) or
             registry. A self-hosted install.sh saves deployment when
             the deployment serves the image.

The CLI also reads from a system-wide config at
/etc/dbgorilla/cli.toml (or the OS equivalent), which IT teams can
deploy via MDM. The system file takes lower priority than the user file
written here.`,
}

// --- set ----------------------------------------------------------------

var configSetCmd = &cobra.Command{
	Use:   "set <key> <value>",
	Short: "Set a configuration value",
	Args:  cobra.ExactArgs(2),
	RunE: func(_ *cobra.Command, args []string) error {
		key, val := args[0], args[1]
		cfg, _ := config.LoadUser()
		switch key {
		case "api-url", "api_url":
			cfg.API.URL = val
		case "insecure":
			b, err := strconv.ParseBool(val)
			if err != nil {
				return fmt.Errorf("invalid boolean for insecure %q (expected: true/false)", val)
			}
			cfg.API.Insecure = b
		case "ca-cert", "ca_cert":
			abs, err := filepath.Abs(val)
			if err != nil {
				return err
			}
			if _, err := httpx.LoadCACert(abs); err != nil {
				return err
			}
			cfg.API.CACert = abs
			val = abs
		case "image-source", "image_source":
			if !slices.Contains(config.ImageSources, val) {
				return fmt.Errorf("invalid image-source %q (expected: %s)", val, strings.Join(config.ImageSources, ", "))
			}
			cfg.API.ImageSource = val
		default:
			return fmt.Errorf("unknown config key %q (supported: api-url, insecure, ca-cert, image-source)", key)
		}
		if err := cfg.SaveUser(); err != nil {
			return fmt.Errorf("cannot save config: %w", err)
		}
		fmt.Println(style.Success(fmt.Sprintf("Set %s = %s", key, val)))
		return nil
	},
}

// --- get ----------------------------------------------------------------

var configGetCmd = &cobra.Command{
	Use:   "get <key>",
	Short: "Show a configuration value (with the source it was resolved from)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := args[0]
		switch key {
		case "api-url", "api_url":
			flagURL, _ := cmd.Flags().GetString("api-url")
			url, source := config.ResolveAPIURL(flagURL)
			fmt.Printf("api-url: %s\n", url)
			fmt.Printf("  source: %s\n", source)
			if source == config.SourceSystem {
				fmt.Printf("  path:   %s\n", config.SystemConfigPath())
			}
			if source == config.SourceDefault {
				fmt.Println("  (built-in production default; override with" +
					" `dbgorilla config set api-url https://your-deployment`)")
			}
			return nil
		case "insecure":
			fmt.Printf("insecure: %t\n", resolveInsecure(cmd))
			return nil
		case "ca-cert", "ca_cert":
			flagURL, _ := cmd.Flags().GetString("api-url")
			apiURL, _ := config.ResolveAPIURL(flagURL)
			fmt.Printf("ca-cert: %s\n", config.ResolveCACert(apiURL))
			return nil
		case "image-source", "image_source":
			flagURL, _ := cmd.Flags().GetString("api-url")
			apiURL, _ := config.ResolveAPIURL(flagURL)
			src := config.ResolveImageSource(apiURL)
			if src == "" {
				src = config.ImageSourceAuto
			}
			fmt.Printf("image-source: %s\n", src)
			return nil
		default:
			return fmt.Errorf("unknown config key %q (supported: api-url, insecure, ca-cert, image-source)", key)
		}
	},
}

// --- unset --------------------------------------------------------------

var configUnsetCmd = &cobra.Command{
	Use:   "unset <key>",
	Short: "Clear a configuration value from the user config",
	Args:  cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		key := args[0]
		cfg, _ := config.LoadUser()
		switch key {
		case "api-url", "api_url":
			cfg.API.URL = ""
		case "insecure":
			cfg.API.Insecure = false
		case "ca-cert", "ca_cert":
			cfg.API.CACert = ""
		case "image-source", "image_source":
			cfg.API.ImageSource = ""
		default:
			return fmt.Errorf("unknown config key %q (supported: api-url, insecure, ca-cert, image-source)", key)
		}
		if err := cfg.SaveUser(); err != nil {
			return fmt.Errorf("cannot save config: %w", err)
		}
		fmt.Println(style.Success(fmt.Sprintf("Unset %s", key)))
		return nil
	},
}
