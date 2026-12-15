package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/Jetscale-ai/cli/internal/api/generated"
)

// DiscoveredResourceFields is the curated projection emitted by resources list.
var DiscoveredResourceFields = []string{
	"id",
	"cloud_account_id",
	"provider",
	"resource_id",
	"resource_arn",
	"name",
	"resource_type",
	"region",
	"status",
	"created_at",
}

const (
	awsDiscoveryFields   = "id,aws_resource_id,resource_arn,aws_resource_name,resource_type,region,status,aws_created_at"
	azureDiscoveryFields = "id,resource_id,resource_name,resource_type,location,is_active,created_time"
	gcpDiscoveryFields   = "id,gcp_resource_id,gcp_short_name,resource_type,region,status,gcp_created_at"
)

// IsSupportedDiscoveryProvider reports whether provider has a discovery list endpoint.
func IsSupportedDiscoveryProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aws", "azure", "gcp":
		return true
	default:
		return false
	}
}

// ListDiscoveredResources lists discovered resources for one cloud account,
// dispatching to the provider's discovery endpoint and stopping once maxItems
// rows have been collected. It returns the normalized projected records and
// the Backend's reported total_count (-1 when absent).
func (c *Client) ListDiscoveredResources(ctx context.Context, accountID, provider, status string, maxItems int) ([]Record, int, error) {
	id, ok := resourceUUID(accountID)
	if !ok {
		return nil, 0, &NotFoundError{Resource: "cloud account", Selector: accountID}
	}
	var isActive *string
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "active":
		v := "true"
		isActive = &v
	case "inactive":
		v := "false"
		isActive = &v
	case "all":
		isActive = nil
	default:
		return nil, 0, fmt.Errorf("invalid status %q", status)
	}

	normalizedProvider := strings.ToLower(strings.TrimSpace(provider))
	var (
		fetch   listCall
		filters map[string]string
	)
	switch normalizedProvider {
	case "aws":
		params := &generated.ListLatestAwsResourceDiscoveriesApiV2CloudAwsDiscoveryResourcesLatestGetParams{
			CloudAccountId: id,
			IsActive:       isActive,
		}
		fetch = func(ctx context.Context, editors ...generated.RequestEditorFn) (*http.Response, error) {
			return c.gen.ListLatestAwsResourceDiscoveriesApiV2CloudAwsDiscoveryResourcesLatestGet(ctx, params, editors...)
		}
		filters = map[string]string{"api_fields": awsDiscoveryFields}
	case "azure":
		fetch = func(ctx context.Context, editors ...generated.RequestEditorFn) (*http.Response, error) {
			return c.gen.GetDiscoveredAzureResourcesApiV2CloudAzureDiscoveryResourcesGet(ctx, nil, editors...)
		}
		filters = map[string]string{
			"cloud_account": "eq " + accountID,
			"api_fields":    azureDiscoveryFields,
		}
		if isActive != nil {
			filters["is_active"] = *isActive
		}
	case "gcp":
		params := &generated.ListGcpResourceDiscoveriesApiV2CloudGcpDiscoveryResourcesGetParams{
			IsActive: isActive,
		}
		fetch = func(ctx context.Context, editors ...generated.RequestEditorFn) (*http.Response, error) {
			return c.gen.ListGcpResourceDiscoveriesApiV2CloudGcpDiscoveryResourcesGet(ctx, params, editors...)
		}
		filters = map[string]string{
			"cloud_account": "eq " + accountID,
			"api_fields":    gcpDiscoveryFields,
		}
	default:
		return nil, 0, fmt.Errorf("unsupported cloud provider %q", provider)
	}

	raw, total, err := c.listAllPages(ctx, fetch, filters, false, maxItems)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Record, 0, len(raw))
	for _, rec := range raw {
		out = append(out, normalizeDiscoveredResource(rec, accountID, normalizedProvider))
	}
	return out, total, nil
}

func normalizeDiscoveredResource(rec Record, accountID, provider string) Record {
	row := Record{
		"id":               rec.ID(),
		"cloud_account_id": accountID,
		"provider":         provider,
	}
	copyField := func(dst, src string) {
		if v, ok := rec[src]; ok {
			row[dst] = v
		}
	}
	copyField("resource_type", "resource_type")
	switch provider {
	case "aws":
		copyField("resource_id", "aws_resource_id")
		copyField("resource_arn", "resource_arn")
		copyField("name", "aws_resource_name")
		copyField("region", "region")
		copyField("status", "status")
		copyField("created_at", "aws_created_at")
	case "azure":
		copyField("resource_id", "resource_id")
		copyField("name", "resource_name")
		copyField("region", "location")
		if active, ok := rec.Bool("is_active"); ok {
			if active {
				row["status"] = "active"
			} else {
				row["status"] = "inactive"
			}
		}
		copyField("created_at", "created_time")
	case "gcp":
		copyField("resource_id", "gcp_resource_id")
		copyField("name", "gcp_short_name")
		copyField("region", "region")
		copyField("status", "status")
		copyField("created_at", "gcp_created_at")
	}
	return row.Project(DiscoveredResourceFields...)
}
