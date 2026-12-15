package cmd

import (
	"fmt"
	"strings"

	"github.com/Jetscale-ai/cli/internal/api"
	"github.com/Jetscale-ai/cli/internal/config"
	"github.com/Jetscale-ai/cli/internal/output"
	"github.com/spf13/cobra"
)

const maxDiscoveredResourceRows = 1000

func newResourcesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "resources",
		Aliases: []string{"resource", "discovered-resources"},
		Short:   "List discovered cloud resources per account",
		GroupID: groupCore,
		Long: `List discovered cloud resources across AWS, Azure and GCP accounts.

list covers the active account (accounts use) or --account when set, and
otherwise every account of the company. Output projects curated metadata only;
resource attributes and tags are excluded.`,
		Example: `  jetscale resources list --company unstable-jetscale
  jetscale resources list --account 402289717651 --limit 20 -o json
  jetscale resources list --company acme --all-accounts --provider aws -q`,
	}
	addResourceFlags(cmd, true)
	cmd.AddCommand(newResourcesListCmd())
	return cmd
}

var discoveredResourceColumns = []output.Column{
	{Header: "Name", Field: func(row interface{}) string {
		r := row.(api.Record)
		if name := r.String("name"); name != "" {
			return name
		}
		return r.String("resource_id")
	}},
	column("Type", "resource_type"),
	column("Region", "region"),
	column("Status", "status"),
	column("Account", "cloud_account_id"),
	column("ID", "id"),
}

func validateResourcesListFlags(cmd *cobra.Command) (limit int, status, provider string, err error) {
	limit, _ = cmd.Flags().GetInt("limit")
	if limit < 1 || limit > maxDiscoveredResourceRows {
		return 0, "", "", usageError(fmt.Errorf("--limit must be between 1 and %d", maxDiscoveredResourceRows))
	}
	status = strings.ToLower(flagString(cmd, "status"))
	switch status {
	case "active", "inactive", "all":
	default:
		return 0, "", "", usageError(fmt.Errorf("--status must be active, inactive or all (got %q)", flagString(cmd, "status")))
	}
	provider = strings.ToLower(flagString(cmd, "provider"))
	if provider != "" && !api.IsSupportedDiscoveryProvider(provider) {
		return 0, "", "", usageError(fmt.Errorf("--provider must be aws, azure or gcp (got %q)", flagString(cmd, "provider")))
	}
	return limit, status, provider, nil
}

func newResourcesListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List discovered resources per cloud account",
		Long: `List discovered resources per cloud account.

Dispatches to each account's provider discovery endpoint (AWS, Azure or GCP),
stops once --limit rows are collected, and projects curated fields only
(resource attributes and tags are excluded).`,
		Args: exactArgs(0),
		Example: `  jetscale resources list --company unstable-jetscale
  jetscale resources list --account 402289717651 --status all --limit 50 -o json
  jetscale resources list --company acme --all-accounts --provider gcp -q`,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			_, _, _, err := validateResourcesListFlags(cmd)
			return err
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			limit, status, providerFilter, err := validateResourcesListFlags(cmd)
			if err != nil {
				return err
			}
			run, err := startResource(cmd)
			if err != nil {
				return err
			}
			defer run.cancel()

			var accounts []api.Record
			explicit := explicitAccount(cmd)
			selector := explicit
			if selector == "" && !flagBool(cmd, "all-accounts") {
				cfg, _ := config.Load()
				selector = config.ResolveAccount(cfg, run.instance, "")
			}
			if selector != "" {
				accounts, err = run.pickAccounts([]string{selector})
			} else {
				accounts, err = run.scopeAccounts()
			}
			if err != nil {
				return err
			}
			if providerFilter != "" {
				accounts = keepRecords(accounts, func(r api.Record) bool {
					return strings.EqualFold(r.String("cloud_provider_type"), providerFilter)
				})
			}

			rows := []api.Record{}
			total := 0
			truncated := false
			for i, account := range accounts {
				if len(rows) >= limit {
					truncated = true
					break
				}
				provider := strings.ToLower(strings.TrimSpace(account.String("cloud_provider_type")))
				if !api.IsSupportedDiscoveryProvider(provider) {
					if explicit != "" {
						return usageError(fmt.Errorf("unsupported cloud provider %q for account %s", account.String("cloud_provider_type"), account.ID()))
					}
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "skipping account %s: unsupported provider %q\n", account.ID(), account.String("cloud_provider_type"))
					continue
				}
				remaining := limit - len(rows)
				found, accountTotal, err := run.client.ListDiscoveredResources(run.ctx, account.ID(), provider, status, remaining)
				if err != nil {
					return apiExit(err)
				}
				if accountTotal >= 0 {
					total += accountTotal
					if accountTotal > len(found) {
						truncated = true
					}
				} else {
					total += len(found)
				}
				rows = append(rows, found...)
				if len(rows) >= limit && i < len(accounts)-1 {
					truncated = true
					break
				}
			}

			if err := run.list(rows, api.DiscoveredResourceFields, discoveredResourceColumns, "resources"); err != nil {
				return err
			}
			if truncated {
				if total > len(rows) {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "showing %d of %d; raise --limit\n", len(rows), total)
				} else {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "showing %d of %d+; raise --limit\n", len(rows), total)
				}
			}
			return nil
		},
	}
	cmd.Flags().Int("limit", 100, fmt.Sprintf("maximum rows (1-%d)", maxDiscoveredResourceRows))
	cmd.Flags().Bool("all-accounts", false, "ignore the active account and list every account in scope")
	cmd.Flags().String("status", "active", "resource status filter: active, inactive or all")
	cmd.Flags().String("provider", "", "only aws, azure or gcp accounts")
	return cmd
}
