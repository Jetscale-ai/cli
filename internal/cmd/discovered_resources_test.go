package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jetscale-ai/cli/internal/config"
)

const (
	testAWSAccountID   = "44444444-4444-4444-8444-444444444441"
	testAzureAccountID = "44444444-4444-4444-8444-444444444442"
	testGCPAccountID   = "44444444-4444-4444-8444-444444444443"
	testOtherAccountID = "44444444-4444-4444-8444-444444444449"

	awsDiscoveryRoute   = "GET /api/v2/cloud/aws/discovery/resources/latest"
	azureDiscoveryRoute = "GET /api/v2/cloud/azure/discovery/resources/"
	gcpDiscoveryRoute   = "GET /api/v2/cloud/gcp/discovery/resources/"
)

var (
	testAWSAccount = map[string]any{
		"id":                  testAWSAccountID,
		"name":                "aws-prod",
		"cloud_provider_type": "AWS",
		"provider_account_id": "402289717651",
	}
	testAzureAccount = map[string]any{
		"id":                  testAzureAccountID,
		"name":                "azure-prod",
		"cloud_provider_type": "AZURE",
		"provider_account_id": "sub-1234",
	}
	testGCPAccount = map[string]any{
		"id":                  testGCPAccountID,
		"name":                "gcp-prod",
		"cloud_provider_type": "GCP",
		"provider_account_id": "jetscale-prod",
	}
)

func TestResourcesHelpWorksOffline(t *testing.T) {
	for _, args := range [][]string{
		{"resources", "--help"},
		{"resources", "list", "--help"},
		{"resource", "list", "--help"},
		{"discovered-resources", "list", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root := newRootCmd()
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatalf("help must work offline: %v", err)
			}
			if stderr.Len() != 0 {
				t.Fatalf("help emitted stderr: %q", stderr.String())
			}
			if !strings.Contains(stdout.String(), "resources") {
				t.Fatalf("unexpected help output: %s", stdout.String())
			}
		})
	}
}

func TestResourcesListRoutesPerProviderWithExactQueryParams(t *testing.T) {
	f, server := newFakeBackend(t)
	f.withCompany()
	f.withAccounts(testAWSAccount, testAzureAccount, testGCPAccount)

	var awsQuery, azureQuery, gcpQuery string
	f.on(awsDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) {
		awsQuery = r.URL.RawQuery
		q := r.URL.Query()
		if q.Get("cloud_account_id") != testAWSAccountID {
			t.Errorf("aws cloud_account_id: %s", r.URL.RawQuery)
		}
		if q.Get("is_active") != "true" || q.Get("api_limit") != "100" || q.Get("api_offset") != "0" || q.Get("api_sort") != "id" {
			t.Errorf("aws query params: %s", r.URL.RawQuery)
		}
		if q.Get("include_recommendation_debug") != "" {
			t.Errorf("aws must not send include_recommendation_debug: %s", r.URL.RawQuery)
		}
		wantFields := "id,aws_resource_id,resource_arn,aws_resource_name,resource_type,region,status,aws_created_at"
		if q.Get("api_fields") != wantFields {
			t.Errorf("aws api_fields = %q, want %q", q.Get("api_fields"), wantFields)
		}
		return list(map[string]any{"id": "a0000000-0000-4000-8000-000000000001", "aws_resource_id": "i-123"})
	})
	f.on(azureDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) {
		azureQuery = r.URL.RawQuery
		q := r.URL.Query()
		if q.Get("cloud_account") != "eq "+testAzureAccountID {
			t.Errorf("azure cloud_account: %s", r.URL.RawQuery)
		}
		if q.Get("is_active") != "true" || q.Get("api_limit") != "100" || q.Get("api_offset") != "0" || q.Get("api_sort") != "id" {
			t.Errorf("azure query params: %s", r.URL.RawQuery)
		}
		if q.Get("include_recommendation_debug") != "" {
			t.Errorf("azure must not send include_recommendation_debug: %s", r.URL.RawQuery)
		}
		wantFields := "id,resource_id,resource_name,resource_type,location,is_active,created_time"
		if q.Get("api_fields") != wantFields {
			t.Errorf("azure api_fields = %q, want %q", q.Get("api_fields"), wantFields)
		}
		return list(map[string]any{"id": "b0000000-0000-4000-8000-000000000001", "resource_id": "/subscriptions/sub-1234/vm1", "is_active": true})
	})
	f.on(gcpDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) {
		gcpQuery = r.URL.RawQuery
		q := r.URL.Query()
		if q.Get("cloud_account") != "eq "+testGCPAccountID {
			t.Errorf("gcp cloud_account: %s", r.URL.RawQuery)
		}
		if q.Get("is_active") != "true" || q.Get("api_limit") != "100" || q.Get("api_offset") != "0" || q.Get("api_sort") != "id" {
			t.Errorf("gcp query params: %s", r.URL.RawQuery)
		}
		if q.Get("include_recommendation_debug") != "" {
			t.Errorf("gcp must not send include_recommendation_debug: %s", r.URL.RawQuery)
		}
		wantFields := "id,gcp_resource_id,gcp_short_name,resource_type,region,status,gcp_created_at"
		if q.Get("api_fields") != wantFields {
			t.Errorf("gcp api_fields = %q, want %q", q.Get("api_fields"), wantFields)
		}
		return list(map[string]any{"id": "c0000000-0000-4000-8000-000000000001", "gcp_resource_id": "123456789"})
	})

	stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
	if code != 0 || stderr != "" {
		t.Fatalf("resources list failed: %d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, raw := range []string{awsQuery, azureQuery, gcpQuery} {
		for _, forbidden := range []string{"resource_attributes", "tags", "constraints", "recommendation", "is_watched"} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("query must not request %q: %s", forbidden, raw)
			}
		}
	}
	rows := decode(t, stdout).([]any)
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d: %s", len(rows), stdout)
	}
}

func TestResourcesListProjectionAndRedaction(t *testing.T) {
	f, server := newFakeBackend(t)
	f.withCompany()
	f.withAccounts(testAWSAccount, testAzureAccount, testGCPAccount)

	const secret = "SECRET_TOKEN_DO_NOT_LEAK_9f8e7d"
	f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
		return list(map[string]any{
			"id":                   "a0000000-0000-4000-8000-000000000001",
			"aws_resource_id":      "i-0abc123",
			"resource_arn":         "arn:aws:ec2:us-east-1:402289717651:instance/i-0abc123",
			"aws_resource_name":    "web-1",
			"resource_type":        "AWS_EC2_INSTANCE",
			"region":               "us-east-1",
			"status":               "running",
			"aws_created_at":       "2026-01-02T03:04:05Z",
			"resource_attributes":  map[string]any{"user_data": secret},
			"tags":                 []map[string]any{{"key": "secret", "value": secret}},
			"recommendation":       map[string]any{"id": "rec-1", "note": secret},
			"is_watched":           true,
			"cooldown_active":      true,
			"recommendation_debug": secret,
		})
	})
	f.on(azureDiscoveryRoute, func(*http.Request, []byte) (int, any) {
		return list(map[string]any{
			"id":                  "b0000000-0000-4000-8000-000000000001",
			"resource_id":         "/subscriptions/sub-1234/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm-1",
			"resource_name":       "",
			"resource_type":       "AZURE_VM",
			"location":            "eastus",
			"is_active":           false,
			"created_time":        "2026-02-03T04:05:06Z",
			"resource_attributes": map[string]any{"secret": secret},
			"tags":                map[string]any{"env": secret},
		})
	})
	f.on(gcpDiscoveryRoute, func(*http.Request, []byte) (int, any) {
		return list(map[string]any{
			"id":                  "c0000000-0000-4000-8000-000000000001",
			"gcp_resource_id":     "987654321",
			"gcp_short_name":      "gce-1",
			"resource_type":       "GCP_COMPUTE_INSTANCE",
			"region":              "us-central1",
			"status":              "RUNNING",
			"gcp_created_at":      "2026-03-04T05:06:07Z",
			"resource_attributes": map[string]any{"metadata": secret},
			"tags":                map[string]any{"k": secret},
			"constraints":         []map[string]any{{"constraint": secret}},
		})
	})

	stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
	if code != 0 || stderr != "" {
		t.Fatalf("json list failed: %d %s %s", code, stdout, stderr)
	}
	if strings.Contains(stdout, secret) {
		t.Fatalf("secret leaked into JSON output: %s", stdout)
	}
	rows := decode(t, stdout).([]any)
	want := []map[string]any{
		{
			"id":               "a0000000-0000-4000-8000-000000000001",
			"cloud_account_id": testAWSAccountID,
			"provider":         "aws",
			"resource_id":      "i-0abc123",
			"resource_arn":     "arn:aws:ec2:us-east-1:402289717651:instance/i-0abc123",
			"name":             "web-1",
			"resource_type":    "AWS_EC2_INSTANCE",
			"region":           "us-east-1",
			"status":           "running",
			"created_at":       "2026-01-02T03:04:05Z",
		},
		{
			"id":               "b0000000-0000-4000-8000-000000000001",
			"cloud_account_id": testAzureAccountID,
			"provider":         "azure",
			"resource_id":      "/subscriptions/sub-1234/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm-1",
			"name":             "",
			"resource_type":    "AZURE_VM",
			"region":           "eastus",
			"status":           "inactive",
			"created_at":       "2026-02-03T04:05:06Z",
		},
		{
			"id":               "c0000000-0000-4000-8000-000000000001",
			"cloud_account_id": testGCPAccountID,
			"provider":         "gcp",
			"resource_id":      "987654321",
			"name":             "gce-1",
			"resource_type":    "GCP_COMPUTE_INSTANCE",
			"region":           "us-central1",
			"status":           "RUNNING",
			"created_at":       "2026-03-04T05:06:07Z",
		},
	}
	for i, w := range want {
		got := rows[i].(map[string]any)
		if !reflect.DeepEqual(got, w) {
			t.Errorf("row %d projection mismatch:\n got: %#v\nwant: %#v", i, got, w)
		}
	}

	tableOut, stderr, code := run(t, server, "resources", "list", "--company", "unstable-jetscale")
	if code != 0 || stderr != "" {
		t.Fatalf("table list failed: %d %s %s", code, tableOut, stderr)
	}
	if strings.Contains(tableOut, secret) {
		t.Fatalf("secret leaked into table output: %s", tableOut)
	}
	for _, wantText := range []string{"NAME", "TYPE", "REGION", "STATUS", "ACCOUNT", "ID", "web-1", "/subscriptions/sub-1234/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm-1", "inactive", "gce-1"} {
		if !strings.Contains(tableOut, wantText) {
			t.Errorf("table missing %q:\n%s", wantText, tableOut)
		}
	}
}

func TestResourcesListAccountSelectionAndUnsupportedProvider(t *testing.T) {
	f, server := newFakeBackend(t)
	f.withCompany()
	unsupportedAccount := map[string]any{
		"id":                  testOtherAccountID,
		"name":                "oracle-dev",
		"cloud_provider_type": "ORACLE",
		"provider_account_id": "ocid-1",
	}
	f.withAccounts(testAWSAccount, testAzureAccount, testGCPAccount, unsupportedAccount)
	f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
		return list(map[string]any{"id": "a0000000-0000-4000-8000-000000000001", "aws_resource_id": "i-1"})
	})
	f.on(azureDiscoveryRoute, func(*http.Request, []byte) (int, any) {
		return list(map[string]any{"id": "b0000000-0000-4000-8000-000000000001", "resource_id": "az-1", "is_active": true})
	})
	f.on(gcpDiscoveryRoute, func(*http.Request, []byte) (int, any) {
		return list(map[string]any{"id": "c0000000-0000-4000-8000-000000000001", "gcp_resource_id": "g-1"})
	})

	// 1. Explicit --account wins.
	stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--account", "402289717651")
	if code != 0 || stderr != "" || len(decode(t, stdout).([]any)) != 1 || f.count(awsDiscoveryRoute) != 1 || f.count(azureDiscoveryRoute) != 0 {
		t.Fatalf("explicit --account must select only that account: %d %s %s", code, stdout, stderr)
	}

	// 2. Active account applies when --account and --all-accounts are omitted.
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Instances["--api-url"] = config.Instance{APIURL: server.URL, ActiveAccount: "azure-prod"}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code = run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
	if code != 0 || stderr != "" || len(decode(t, stdout).([]any)) != 1 || f.count(azureDiscoveryRoute) != 1 {
		t.Fatalf("active account must be used by default: %d %s %s", code, stdout, stderr)
	}

	// 3. --all-accounts ignores active account and fans out, skipping unsupported provider with stderr note.
	stdout, stderr, code = run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--all-accounts")
	if code != 0 || len(decode(t, stdout).([]any)) != 3 || !strings.Contains(stderr, "unsupported provider") {
		t.Fatalf("--all-accounts fan-out failed: %d stdout=%s stderr=%q", code, stdout, stderr)
	}

	// 4. --provider narrows the account set (case-insensitive).
	stdout, stderr, code = run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--all-accounts", "--provider", "GCP")
	rows := decode(t, stdout).([]any)
	if code != 0 || stderr != "" || len(rows) != 1 || rows[0].(map[string]any)["provider"] != "gcp" {
		t.Fatalf("--provider GCP must narrow to GCP only: %d %s %s", code, stdout, stderr)
	}

	// 5. Explicit --account on an unsupported provider exits 2.
	_, stderr, code = run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--account", "oracle-dev")
	if code != ExitUsage || !strings.Contains(stderr, "unsupported cloud provider") {
		t.Fatalf("explicit unsupported provider must exit 2: %d %q", code, stderr)
	}
}

func TestResourcesListStatusMapping(t *testing.T) {
	for _, tc := range []struct {
		status       string
		wantIsActive string
		wantPresent  bool
	}{
		{"active", "true", true},
		{"inactive", "false", true},
		{"all", "", false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f, server := newFakeBackend(t)
			f.withCompany()
			f.withAccounts(testAWSAccount, testAzureAccount, testGCPAccount)
			check := func(provider string, r *http.Request) {
				_, present := r.URL.Query()["is_active"]
				if present != tc.wantPresent || r.URL.Query().Get("is_active") != tc.wantIsActive {
					t.Errorf("%s --status %s: is_active present=%v value=%q (raw: %s)", provider, tc.status, present, r.URL.Query().Get("is_active"), r.URL.RawQuery)
				}
			}
			f.on(awsDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) { check("aws", r); return list() })
			f.on(azureDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) { check("azure", r); return list() })
			f.on(gcpDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) { check("gcp", r); return list() })

			_, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--status", tc.status)
			if code != 0 {
				t.Fatalf("--status %s exited %d", tc.status, code)
			}
		})
	}
}

func TestResourcesListPaginationLimitAndBounds(t *testing.T) {
	t.Run("limit stops further pages and accounts and prints stderr note", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount, testAzureAccount)
		f.on(awsDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("api_offset") != "0" {
				t.Errorf("must not fetch page 2 once --limit is reached")
			}
			items := make([]map[string]any, 100)
			for i := range items {
				items[i] = map[string]any{"id": fmt.Sprintf("a0000000-0000-4000-8000-%012d", i+1), "aws_resource_id": fmt.Sprintf("i-%d", i+1)}
			}
			return http.StatusOK, map[string]any{"data": items, "meta": map[string]any{"total_count": 250}}
		})
		f.on(azureDiscoveryRoute, func(*http.Request, []byte) (int, any) {
			t.Errorf("must not query second account once --limit is reached")
			return list()
		})

		stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--limit", "50", "--max-pages", "1")
		if code != 0 {
			t.Fatalf("--limit must win over --max-pages: %d stdout=%s stderr=%s", code, stdout, stderr)
		}
		rows := decode(t, stdout).([]any)
		if len(rows) != 50 {
			t.Fatalf("expected 50 rows, got %d", len(rows))
		}
		if !strings.Contains(stderr, "showing 50 of 250; raise --limit") {
			t.Fatalf("expected truncation note on stderr, got %q", stderr)
		}
		if f.count(awsDiscoveryRoute) != 1 || f.count(azureDiscoveryRoute) != 0 {
			t.Fatalf("unexpected request counts: aws=%d azure=%d", f.count(awsDiscoveryRoute), f.count(azureDiscoveryRoute))
		}
	})

	t.Run("multi-page read succeeds", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount)
		f.on(awsDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) {
			offset, _ := strconv.Atoi(r.URL.Query().Get("api_offset"))
			count := 100
			if offset == 100 {
				count = 20
			}
			items := make([]map[string]any, count)
			for i := range items {
				items[i] = map[string]any{"id": fmt.Sprintf("a0000000-0000-4000-8000-%012d", offset+i+1)}
			}
			return http.StatusOK, map[string]any{"data": items, "meta": map[string]any{"total_count": 120}}
		})

		stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--limit", "200")
		if code != 0 || stderr != "" {
			t.Fatalf("multi-page read failed: %d %s", code, stderr)
		}
		if len(decode(t, stdout).([]any)) != 120 || f.count(awsDiscoveryRoute) != 2 {
			t.Fatalf("expected 120 rows across 2 pages, got %d calls", f.count(awsDiscoveryRoute))
		}
	})

	t.Run("repeated id fails with invalid_response", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount)
		f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
			return list(
				map[string]any{"id": "a0000000-0000-4000-8000-000000000001"},
				map[string]any{"id": "a0000000-0000-4000-8000-000000000001"},
			)
		})
		stdout, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
		body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
		if code != ExitFailure || body["reason"] != "invalid_response" {
			t.Fatalf("repeated id must fail invalid_response: %d %v", code, body)
		}
	})

	t.Run("changed total fails", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount)
		f.on(awsDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) {
			offset, _ := strconv.Atoi(r.URL.Query().Get("api_offset"))
			total := 120
			count := 100
			if offset == 100 {
				total = 121
				count = 21
			}
			items := make([]map[string]any, count)
			for i := range items {
				items[i] = map[string]any{"id": fmt.Sprintf("a0000000-0000-4000-8000-%012d", offset+i+1)}
			}
			return http.StatusOK, map[string]any{"data": items, "meta": map[string]any{"total_count": total}}
		})
		_, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--limit", "200")
		if code != ExitFailure {
			t.Fatalf("changed total must exit 1, got %d", code)
		}
	})

	t.Run("max-pages gives page_bound when limit not reached", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount)
		f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
			items := make([]map[string]any, 100)
			for i := range items {
				items[i] = map[string]any{"id": fmt.Sprintf("a0000000-0000-4000-8000-%012d", i+1)}
			}
			return http.StatusOK, map[string]any{"data": items, "meta": map[string]any{"total_count": 250}}
		})
		stdout, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--limit", "150", "--max-pages", "1")
		body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
		if code != ExitFailure || body["reason"] != "page_bound" {
			t.Fatalf("exceeding --max-pages must fail page_bound: %d %v", code, body)
		}
	})
}

func TestResourcesListEmptyAndQuiet(t *testing.T) {
	f, server := newFakeBackend(t)
	f.withCompany()
	f.withAccounts(testAWSAccount)
	f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) { return list() })

	stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
	if code != 0 || stderr != "" || strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("empty json must be []: %d %q %q", code, stdout, stderr)
	}
	stdout, stderr, code = run(t, server, "resources", "list", "--company", "unstable-jetscale")
	if code != 0 || stderr != "" || strings.TrimSpace(stdout) != "No resources found." {
		t.Fatalf("empty table must say No resources found.: %d %q %q", code, stdout, stderr)
	}
	stdout, stderr, code = run(t, server, "resources", "list", "--company", "unstable-jetscale", "-q")
	if code != 0 || stderr != "" || stdout != "" {
		t.Fatalf("empty -q must print nothing: %d %q %q", code, stdout, stderr)
	}

	f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
		return list(
			map[string]any{"id": "a0000000-0000-4000-8000-000000000001"},
			map[string]any{"id": "a0000000-0000-4000-8000-000000000002"},
		)
	})
	stdout, stderr, code = run(t, server, "resources", "list", "--company", "unstable-jetscale", "-q")
	want := "a0000000-0000-4000-8000-000000000001\na0000000-0000-4000-8000-000000000002\n"
	if code != 0 || stderr != "" || stdout != want {
		t.Fatalf("-q must print row IDs: %d %q %q", code, stdout, stderr)
	}
}

func TestResourcesListExitCodesAndTransientFlag(t *testing.T) {
	t.Run("exit 2 before auth with zero HTTP calls", func(t *testing.T) {
		for _, args := range [][]string{
			{"resources", "list", "--limit", "0"},
			{"resources", "list", "--limit", "1001"},
			{"resources", "list", "--status", "bogus"},
			{"resources", "list", "--provider", "oracle"},
			{"resources", "list", "--provider", "oracle", "--login", "test@example.invalid", "--password-stdin"},
		} {
			f, server := newFakeBackend(t)
			_, _, code := run(t, server, append([]string{"-o", "json"}, args...)...)
			if code != ExitUsage {
				t.Fatalf("%v: expected exit 2, got %d", args, code)
			}
			f.mu.Lock()
			n := len(f.requests)
			f.mu.Unlock()
			if n != 0 {
				t.Fatalf("%v: made %d HTTP calls on usage error", args, n)
			}
		}
	})

	t.Run("exit 3 not_found", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount)
		stdout, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--account", "no-such-account")
		body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
		if code != ExitNotFound || body["reason"] != "not_found" || body["transient"] != false {
			t.Fatalf("expected exit 3 not_found: %d %v", code, body)
		}
	})

	t.Run("exit 4 multiple_matches", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(
			map[string]any{"id": testAWSAccountID, "name": "dup-acct", "cloud_provider_type": "AWS"},
			map[string]any{"id": testAzureAccountID, "name": "dup-acct", "cloud_provider_type": "AZURE"},
		)
		stdout, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--account", "dup-acct")
		body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
		if code != ExitConflict || body["reason"] != "multiple_matches" || body["transient"] != false {
			t.Fatalf("expected exit 4 multiple_matches: %d %v", code, body)
		}
	})

	t.Run("exit 5 for 401 and 403 with required_permission", func(t *testing.T) {
		for _, tc := range []struct {
			status int
			reason string
		}{
			{http.StatusUnauthorized, "unauthenticated"},
			{http.StatusForbidden, "forbidden"},
		} {
			f, server := newFakeBackend(t)
			f.withCompany()
			f.withAccounts(testAWSAccount)
			f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
				return backendError(tc.status, "PERMISSION_DENIED")
			})
			stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
			body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
			if code != ExitForbidden || body["reason"] != tc.reason || body["transient"] != false {
				t.Fatalf("HTTP %d: got %d %v", tc.status, code, body)
			}
			if tc.status == http.StatusForbidden && body["required_permission"] != "SUPERUSER_REQUIRED" {
				t.Fatalf("403 must carry required_permission: %v", body)
			}
			if strings.Contains(stdout+stderr, "internal detail that must not leak") {
				t.Fatalf("backend free text leaked: %s %s", stdout, stderr)
			}
			if f.count(awsDiscoveryRoute) != 1 {
				t.Fatalf("must not retry on %d: %d calls", tc.status, f.count(awsDiscoveryRoute))
			}
		}
	})

	t.Run("exit 6 timeout", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount)
		f.on(awsDiscoveryRoute, func(r *http.Request, _ []byte) (int, any) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return list()
		})
		stdout, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale", "--timeout", "100ms")
		body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
		if code != ExitTimeout || body["reason"] != "timeout" || body["transient"] != true {
			t.Fatalf("expected exit 6 timeout: %d %v", code, body)
		}
	})

	t.Run("exit 1 with transient only on 429 502 503 504", func(t *testing.T) {
		for _, tc := range []struct {
			status    int
			transient bool
		}{
			{http.StatusInternalServerError, false},
			{http.StatusTooManyRequests, true},
			{http.StatusBadGateway, true},
			{http.StatusServiceUnavailable, true},
			{http.StatusGatewayTimeout, true},
		} {
			f, server := newFakeBackend(t)
			f.withCompany()
			f.withAccounts(testAWSAccount)
			f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
				return backendError(tc.status, "BACKEND_FAILURE")
			})
			stdout, stderr, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
			body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
			if code != ExitFailure || body["transient"] != tc.transient {
				t.Fatalf("HTTP %d: got code=%d body=%v (want transient=%v)", tc.status, code, body, tc.transient)
			}
			if strings.Contains(stdout+stderr, "internal detail that must not leak") {
				t.Fatalf("backend free text leaked: %s %s", stdout, stderr)
			}
			if f.count(awsDiscoveryRoute) != 1 {
				t.Fatalf("must not retry on %d: %d calls", tc.status, f.count(awsDiscoveryRoute))
			}
		}
	})

	t.Run("exit 1 invalid_response on malformed JSON", func(t *testing.T) {
		f, server := newFakeBackend(t)
		f.withCompany()
		f.withAccounts(testAWSAccount)
		f.on(awsDiscoveryRoute, func(*http.Request, []byte) (int, any) {
			return http.StatusOK, json.RawMessage(`{"unexpected":true}`)
		})
		stdout, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
		body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
		if code != ExitFailure || body["reason"] != "invalid_response" || body["transient"] != false {
			t.Fatalf("expected invalid_response: %d %v", code, body)
		}
	})

	t.Run("exit 1 transport on closed server", func(t *testing.T) {
		_, server := newFakeBackend(t)
		server.Close()
		stdout, _, code := run(t, server, "-o", "json", "resources", "list", "--company", "unstable-jetscale")
		body := decode(t, stdout).(map[string]any)["error"].(map[string]any)
		if code != ExitFailure || body["reason"] != "transport" || body["transient"] != true {
			t.Fatalf("expected exit 1 transport transient=true: %d %v", code, body)
		}
	})
}
