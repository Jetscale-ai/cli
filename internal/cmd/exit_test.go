package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Jetscale-ai/cli/internal/api"
	"github.com/Jetscale-ai/cli/internal/buildinfo"
)

// exitCase is one row of the published exit contract: an API-layer failure and
// the code, reason token, retry advice and JSON fields it must map onto.
type exitCase struct {
	name      string
	err       error
	code      int
	reason    string
	transient bool
	fields    map[string]any
	// message, when non-empty, asserts the exact error message.
	message string
	// try is a substring of the "Try:" hint; empty means no hint is printed.
	try string
}

func exitCases() []exitCase {
	const apiName, permission = "GENERIC_PERMISSION_DENIED", "SUPERUSER_REQUIRED"
	status := func(n int) map[string]any { return map[string]any{"status": n} }
	return []exitCase{
		{name: "400 backend rejected", err: &api.APIError{Status: 400}, code: ExitFailure, reason: "backend_rejected", fields: status(400)},
		{
			name: "400 focus_data_unavailable stays generic",
			err:  &api.APIError{Status: 400, Name: "focus_data_unavailable"},
			code: ExitFailure, reason: "backend_rejected",
			fields:  map[string]any{"status": 400, "api_error_name": "focus_data_unavailable"},
			message: "backend rejected the request (HTTP 400, focus_data_unavailable)",
		},
		{name: "401 unauthenticated", err: &api.APIError{Status: 401}, code: ExitForbidden, reason: "unauthenticated", fields: status(401), try: "auth login"},
		{
			name: "403 forbidden with name and permission",
			err:  &api.APIError{Status: 403, Name: apiName, RequiredPermission: permission},
			code: ExitForbidden, reason: "forbidden",
			fields: map[string]any{"status": 403, "api_error_name": apiName, "required_permission": permission},
		},
		{name: "403 forbidden without name", err: &api.APIError{Status: 403}, code: ExitForbidden, reason: "forbidden", fields: status(403)},
		{name: "404 backend not found", err: &api.APIError{Status: 404, Name: "NOT_FOUND"}, code: ExitNotFound, reason: "not_found", fields: map[string]any{"status": 404, "api_error_name": "NOT_FOUND"}},
		{name: "409 conflict", err: &api.APIError{Status: 409, Name: "ALREADY_EXISTS"}, code: ExitConflict, reason: "conflict", fields: map[string]any{"status": 409, "api_error_name": "ALREADY_EXISTS"}},
		{
			name: "422 focus_data_unavailable",
			err:  &api.APIError{Status: 422, Name: "focus_data_unavailable"},
			code: ExitFailure, reason: "backend_rejected",
			fields:  map[string]any{"status": 422, "api_error_name": "focus_data_unavailable"},
			message: "FOCUS cost data is not available for this resource (HTTP 422, focus_data_unavailable)",
			try:     "check its FOCUS cost source with jetscale cost-sources list --company <company>, then jetscale accounts wait <account> --company <company> --for cost_focus",
		},
		{
			name: "422 REQUEST_VALIDATION_FAILED stays generic",
			err:  &api.APIError{Status: 422, Name: "REQUEST_VALIDATION_FAILED"},
			code: ExitFailure, reason: "backend_rejected",
			fields:  map[string]any{"status": 422, "api_error_name": "REQUEST_VALIDATION_FAILED"},
			message: "backend rejected the request (HTTP 422, REQUEST_VALIDATION_FAILED)",
		},
		{
			name: "422 UNPROCESSABLE_ENTITY stays generic",
			err:  &api.APIError{Status: 422, Name: "UNPROCESSABLE_ENTITY"},
			code: ExitFailure, reason: "backend_rejected",
			fields:  map[string]any{"status": 422, "api_error_name": "UNPROCESSABLE_ENTITY"},
			message: "backend rejected the request (HTTP 422, UNPROCESSABLE_ENTITY)",
		},
		{
			name: "422 nameless stays generic",
			err:  &api.APIError{Status: 422},
			code: ExitFailure, reason: "backend_rejected",
			fields:  status(422),
			message: "backend rejected the request (HTTP 422)",
		},
		{name: "429 rate limited", err: &api.APIError{Status: 429}, code: ExitFailure, reason: "backend_rejected", transient: true, fields: status(429)},
		{name: "500 backend error", err: &api.APIError{Status: 500}, code: ExitFailure, reason: "backend_error", fields: status(500)},
		{name: "502 bad gateway", err: &api.APIError{Status: 502}, code: ExitFailure, reason: "backend_error", transient: true, fields: status(502)},
		{name: "503 unavailable", err: &api.APIError{Status: 503}, code: ExitFailure, reason: "backend_error", transient: true, fields: status(503)},
		{name: "504 gateway timeout", err: &api.APIError{Status: 504}, code: ExitFailure, reason: "backend_error", transient: true, fields: status(504)},
		{
			name: "wrapped backend rejection",
			err:  fmt.Errorf("listing companies: %w", &api.APIError{Status: 403, Name: apiName}),
			code: ExitForbidden, reason: "forbidden",
			fields: map[string]any{"status": 403, "api_error_name": apiName},
		},
		{name: "company not found", err: &api.NotFoundError{Resource: "company", Selector: "absent-co"}, code: ExitNotFound, reason: "not_found", try: "companies list"},
		{name: "business unit not found", err: &api.NotFoundError{Resource: "business unit", Selector: "absent"}, code: ExitNotFound, reason: "not_found", try: "business-units list --company <company>"},
		{name: "unlisted resource not found", err: &api.NotFoundError{Resource: "widget", Selector: "absent"}, code: ExitNotFound, reason: "not_found"},
		{name: "ambiguous selector", err: &api.AmbiguousError{Resource: "company", Selector: "acme", Count: 2}, code: ExitConflict, reason: "multiple_matches", try: "select by ID"},
		{
			name: "conflict with id",
			err:  &api.ConflictError{Resource: "company", Reason: "name_taken", ID: testCompanyID},
			code: ExitConflict, reason: "name_taken", fields: map[string]any{"id": testCompanyID},
		},
		{name: "conflict without id", err: &api.ConflictError{Resource: "company", Reason: "domain_taken"}, code: ExitConflict, reason: "domain_taken"},
		{name: "uncertain write", err: &api.UncertainError{Resource: "license"}, code: ExitFailure, reason: "outcome_uncertain", try: "do not resend"},
		{name: "bare uncertain sentinel", err: api.ErrUncertain, code: ExitFailure, reason: "outcome_uncertain", try: "do not resend"},
		{name: "deadline exceeded", err: context.DeadlineExceeded, code: ExitTimeout, reason: "timeout", transient: true},
		{name: "wrapped deadline exceeded", err: fmt.Errorf("waiting: %w", context.DeadlineExceeded), code: ExitTimeout, reason: "timeout", transient: true},
		{name: "transport timeout is a timeout", err: fmt.Errorf("%w: %w", api.ErrTransport, context.DeadlineExceeded), code: ExitTimeout, reason: "timeout", transient: true},
		{name: "transport failure", err: api.ErrTransport, code: ExitFailure, reason: "transport", transient: true},
		{name: "wrapped transport failure", err: fmt.Errorf("reading: %w", api.ErrTransport), code: ExitFailure, reason: "transport", transient: true},
		{name: "invalid response", err: api.ErrInvalidResponse, code: ExitFailure, reason: "invalid_response"},
		{name: "unclassified error", err: errors.New("boom"), code: ExitFailure, reason: "error"},
	}
}

func sameFields(got, want map[string]any) bool {
	if len(got) != len(want) {
		return false
	}
	for key, value := range want {
		if actual, ok := got[key]; !ok || !reflect.DeepEqual(actual, value) {
			return false
		}
	}
	return true
}

// finishCapture runs finish for err under the given -o format.
func finishCapture(t *testing.T, format string, err error) (stdout, stderr string, code int) {
	t.Helper()
	t.Setenv(buildinfo.EnvVar("CONFIG_DIR"), t.TempDir())
	previous := flagOutput
	t.Cleanup(func() { flagOutput = previous })
	root := newRootCmd()
	flagOutput = format
	child, _, findErr := root.Find([]string{"companies", "list"})
	if findErr != nil {
		t.Fatal(findErr)
	}
	var out, errOut bytes.Buffer
	code = finish(root, child, err, &out, &errOut)
	return out.String(), errOut.String(), code
}

// exitEnvelope decodes stdout as exactly one {"error": {...}} document.
func exitEnvelope(t *testing.T, stdout string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(stdout))
	var doc map[string]map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout is not a JSON error document: %v\n%s", err, stdout)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		t.Fatalf("a second JSON document followed the error object (%v):\n%s", err, stdout)
	}
	body, ok := doc["error"]
	if !ok || len(doc) != 1 {
		t.Fatalf("stdout must hold a single error object: %s", stdout)
	}
	return body
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestExitCodeConstantsArePublishedValues(t *testing.T) {
	for _, tc := range []struct {
		name      string
		got, want int
	}{
		{"ExitOK", ExitOK, 0},
		{"ExitFailure", ExitFailure, 1},
		{"ExitUsage", ExitUsage, 2},
		{"ExitNotFound", ExitNotFound, 3},
		{"ExitConflict", ExitConflict, 4},
		{"ExitForbidden", ExitForbidden, 5},
		{"ExitTimeout", ExitTimeout, 6},
		{"ExitDrift", ExitDrift, 7},
	} {
		if tc.got != tc.want {
			t.Errorf("%s is part of the published contract: want %d, got %d", tc.name, tc.want, tc.got)
		}
	}
}

func TestApiExitMapsEveryErrorClass(t *testing.T) {
	if got := apiExit(nil); got != nil {
		t.Fatalf("no error must stay no error, got %v", got)
	}
	for _, tc := range exitCases() {
		t.Run(tc.name, func(t *testing.T) {
			got := apiExit(tc.err)
			var exit *ExitError
			if !errors.As(got, &exit) {
				t.Fatalf("apiExit must return an *ExitError, got %T", got)
			}
			if exit.Code != tc.code || exit.Reason != tc.reason || exit.Transient != tc.transient {
				t.Fatalf("want code %d reason %q transient %v, got code %d reason %q transient %v", tc.code, tc.reason, tc.transient, exit.Code, exit.Reason, exit.Transient)
			}
			if !sameFields(exit.Fields, tc.fields) {
				t.Fatalf("want fields %v, got %v", tc.fields, exit.Fields)
			}
			if exit.Printed {
				t.Fatal("a mapped API error has not printed a result document")
			}
			if tc.message != "" && exit.Error() != tc.message {
				t.Fatalf("want message %q, got %q", tc.message, exit.Error())
			}
			if !errors.Is(got, tc.err) {
				t.Fatalf("the original error must stay reachable through Unwrap: %v", got)
			}
			var wantAPI *api.APIError
			if errors.As(tc.err, &wantAPI) {
				var gotAPI *api.APIError
				if !errors.As(got, &gotAPI) || gotAPI != wantAPI {
					t.Fatalf("errors.As(*api.APIError) must still unwrap to %+v, got %+v", wantAPI, gotAPI)
				}
			}
		})
	}
}

func TestApiExitPassesExistingExitErrorsThrough(t *testing.T) {
	inner := &ExitError{Code: ExitDrift, Reason: "drift", Err: &api.APIError{Status: 500}}
	for name, err := range map[string]error{"direct": inner, "wrapped": fmt.Errorf("apply: %w", inner)} {
		t.Run(name, func(t *testing.T) {
			got := apiExit(err)
			if got != err {
				t.Fatalf("an existing ExitError must pass through unchanged, got %v", got)
			}
			var exit *ExitError
			if !errors.As(got, &exit) || exit != inner || exit.Code != ExitDrift || exit.Reason != "drift" {
				t.Fatalf("passthrough remapped the exit: %+v", exit)
			}
		})
	}
}

func TestFinishWritesPublishedErrorEnvelopeForEveryErrorClass(t *testing.T) {
	for _, tc := range exitCases() {
		t.Run(tc.name, func(t *testing.T) {
			mapped := apiExit(tc.err)
			stdout, stderr, code := finishCapture(t, "json", mapped)
			if code != tc.code {
				t.Fatalf("want exit %d, got %d", tc.code, code)
			}
			body := exitEnvelope(t, stdout)

			want := map[string]any{"code": nil, "reason": nil, "message": nil, "transient": nil}
			if tc.try != "" {
				want["try"] = nil
			}
			for key := range tc.fields {
				want[key] = nil
			}
			if !reflect.DeepEqual(sortedKeys(body), sortedKeys(want)) {
				t.Fatalf("envelope keys: want %v, got %v", sortedKeys(want), sortedKeys(body))
			}
			if body["code"] != float64(tc.code) || body["reason"] != tc.reason || body["transient"] != tc.transient {
				t.Fatalf("envelope disagrees with the exit: %v", body)
			}
			if body["message"] != mapped.Error() {
				t.Fatalf("message must be the error text, got %v", body["message"])
			}
			if tc.message != "" && body["message"] != tc.message {
				t.Fatalf("want message %q, got %v", tc.message, body["message"])
			}
			for key, value := range tc.fields {
				if fmt.Sprint(body[key]) != fmt.Sprint(value) {
					t.Fatalf("envelope field %s: want %v, got %v", key, value, body[key])
				}
			}

			if !strings.HasPrefix(stderr, "Error: "+mapped.Error()+"\n") {
				t.Fatalf("stderr must lead with the Error line: %q", stderr)
			}
			if tc.try == "" {
				if strings.Contains(stderr, "Try:") || body["try"] != nil {
					t.Fatalf("no hint expected: %q %v", stderr, body["try"])
				}
				return
			}
			hint, _ := body["try"].(string)
			if !strings.Contains(hint, tc.try) || !strings.Contains(stderr, "Try: "+hint+"\n") {
				t.Fatalf("hint must contain %q in both envelope and stderr: %q %q", tc.try, hint, stderr)
			}
		})
	}
}

func TestFinishDoesNotAddSecondJSONObjectWhenResultPrinted(t *testing.T) {
	printed := &ExitError{Code: ExitDrift, Reason: "drift", Err: errors.New("company differs from the request"), Printed: true}
	stdout, stderr, code := finishCapture(t, "json", printed)
	if code != ExitDrift {
		t.Fatalf("Printed must not change the exit code: %d", code)
	}
	if stdout != "" {
		t.Fatalf("a printed result must not gain an error document: %q", stdout)
	}
	if !strings.Contains(stderr, "Error: company differs from the request\n") || !strings.Contains(stderr, "Try: inspect with get; nothing was changed\n") {
		t.Fatalf("stderr still carries the Error and Try lines: %q", stderr)
	}

	unprinted := &ExitError{Code: ExitDrift, Reason: "drift", Err: errors.New("company differs from the request")}
	stdout, _, code = finishCapture(t, "json", unprinted)
	body := exitEnvelope(t, stdout)
	if code != ExitDrift || body["reason"] != "drift" || body["code"] != float64(ExitDrift) {
		t.Fatalf("an unprinted drift exits %d with one error object: %d %v", ExitDrift, code, body)
	}
}

func TestFinishWritesErrorObjectOnlyForJSONOutput(t *testing.T) {
	err := &ExitError{Code: ExitNotFound, Reason: "not_found", Err: errors.New("company \"x\" not found")}
	stdout, stderr, code := finishCapture(t, "table", err)
	if code != ExitNotFound || stdout != "" || !strings.HasPrefix(stderr, "Error: company \"x\" not found\n") {
		t.Fatalf("table output keeps errors on stderr: %d %q %q", code, stdout, stderr)
	}
	stdout, _, code = finishCapture(t, "JSON", err)
	if body := exitEnvelope(t, stdout); code != ExitNotFound || body["reason"] != "not_found" {
		t.Fatalf("the json format is case-insensitive: %d %v", code, body)
	}
}

func TestFinishPassesExistingExitCodesThrough(t *testing.T) {
	if _, _, code := finishCapture(t, "json", nil); code != ExitOK {
		t.Fatalf("no error must exit %d, got %d", ExitOK, code)
	}
	if stdout, stderr, _ := finishCapture(t, "json", nil); stdout != "" || stderr != "" {
		t.Fatalf("success writes nothing: %q %q", stdout, stderr)
	}
	for _, code := range []int{ExitFailure, ExitUsage, ExitNotFound, ExitConflict, ExitForbidden, ExitTimeout, ExitDrift} {
		t.Run("exit "+strconv.Itoa(code), func(t *testing.T) {
			wrapped := fmt.Errorf("command failed: %w", &ExitError{Code: code, Reason: "kept", Err: errors.New("cause")})
			stdout, _, got := finishCapture(t, "json", wrapped)
			if got != code {
				t.Fatalf("a wrapped ExitError keeps its code %d, got %d", code, got)
			}
			if body := exitEnvelope(t, stdout); body["reason"] != "kept" || body["code"] != float64(code) {
				t.Fatalf("a wrapped ExitError keeps its reason: %v", body)
			}
		})
	}
}

func TestFinishExitsOneWithoutEnvelopeForPlainErrors(t *testing.T) {
	stdout, stderr, code := finishCapture(t, "json", errors.New("disk exploded"))
	if code != ExitFailure || stdout != "" || stderr != "Error: disk exploded\n" {
		t.Fatalf("a plain error exits %d on stderr alone: %d %q %q", ExitFailure, code, stdout, stderr)
	}
}

func TestFinishRecognizesCobraUsageErrors(t *testing.T) {
	for _, message := range []string{
		`unknown command "nosuchcmd" for "jetscale"`,
		`unknown flag: --no-such-flag`,
		`unknown shorthand flag: 'Z' in -Z`,
		`accepts 1 arg(s), received 0`,
		`accepts 2 arg(s), received 3`,
		`requires at least 1 arg(s), only received 0`,
		`requires at most 1 arg(s), received 2`,
		`invalid argument "maybe" for "--yes" flag: strconv.ParseBool: parsing "maybe": invalid syntax`,
		`flag needs an argument: 'o' in -o`,
		`required flag(s) "company" not set`,
		`if any flags in the group [login password-stdin] are set they must all be set; missing [password-stdin]`,
	} {
		t.Run(message, func(t *testing.T) {
			stdout, stderr, code := finishCapture(t, "json", errors.New(message))
			if code != ExitUsage {
				t.Fatalf("cobra usage error must exit %d, got %d", ExitUsage, code)
			}
			body := exitEnvelope(t, stdout)
			if body["reason"] != "usage" || body["code"] != float64(ExitUsage) || body["transient"] != false || body["message"] != message {
				t.Fatalf("unexpected usage envelope: %v", body)
			}
			hint, _ := body["try"].(string)
			if !strings.HasSuffix(hint, " companies list --help") || !strings.Contains(stderr, "Try: "+hint+"\n") {
				t.Fatalf("usage errors point at the command's --help: %q %q", hint, stderr)
			}
			if !strings.HasPrefix(stderr, "Error: "+message+"\n") {
				t.Fatalf("stderr must lead with the Error line: %q", stderr)
			}
		})
	}
}

func TestFinishOnlyMatchesCobraUsagePrefixes(t *testing.T) {
	for _, message := range []string{
		`backend said: unknown flag: --x`,
		`Unknown command "x"`,
		` unknown flag: --x`,
		`the request failed: accepts 1 arg(s)`,
		`required resource not found`,
	} {
		t.Run(message, func(t *testing.T) {
			stdout, stderr, code := finishCapture(t, "json", errors.New(message))
			if code != ExitFailure || stdout != "" || stderr != "Error: "+message+"\n" {
				t.Fatalf("only a leading cobra phrase is a usage error: %d %q %q", code, stdout, stderr)
			}
		})
	}
}

func TestCobraParseFailuresExitTwoThroughTheRealRoot(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"unknown command", []string{"nosuchcmd"}, "unknown command"},
		{"unexpected argument", []string{"version", "extra"}, "unknown command"},
		{"too few arguments", []string{"config", "get"}, "accepts 1 arg(s), received 0"},
		{"too many arguments", []string{"config", "set", "a", "b", "c"}, "accepts 2 arg(s), received 3"},
		{"unknown flag", []string{"companies", "list", "--no-such-flag"}, "unknown flag"},
		{"unknown shorthand flag", []string{"companies", "list", "-Z"}, "unknown shorthand flag"},
		{"flag without value", []string{"companies", "list", "-o"}, "flag needs an argument"},
		{"missing positional argument", []string{"companies", "get"}, "accepts 1 arg(s), received 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, server := newFakeBackend(t)
			_, stderr, code := run(t, server, tc.args...)
			if code != ExitUsage {
				t.Fatalf("%v must exit %d, got %d (stderr %q)", tc.args, ExitUsage, code, stderr)
			}
			if !strings.Contains(stderr, "Error: "+tc.want) && !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr must carry %q: %q", tc.want, stderr)
			}
			if !strings.Contains(stderr, "Try: ") || !strings.Contains(stderr, "--help") {
				t.Fatalf("usage errors must hint --help: %q", stderr)
			}
		})
	}
}

func TestBackendStatusesMapOntoExitContractWithoutLeakingCauses(t *testing.T) {
	fixtures := []struct {
		name  string
		build func(int, string) (int, any)
	}{
		{"detail", backendError},
		{"top_level", backendErrorTopLevel},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			for _, tc := range []struct {
				status    int
				code      int
				reason    string
				transient bool
			}{
				{http.StatusUnauthorized, ExitForbidden, "unauthenticated", false},
				{http.StatusForbidden, ExitForbidden, "forbidden", false},
				{http.StatusNotFound, ExitNotFound, "not_found", false},
				{http.StatusConflict, ExitConflict, "conflict", false},
				{http.StatusTooManyRequests, ExitFailure, "backend_rejected", true},
				{http.StatusInternalServerError, ExitFailure, "backend_error", false},
				{http.StatusBadGateway, ExitFailure, "backend_error", true},
				{http.StatusServiceUnavailable, ExitFailure, "backend_error", true},
				{http.StatusGatewayTimeout, ExitFailure, "backend_error", true},
			} {
				t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
					f, server := newFakeBackend(t)
					f.on("GET /api/v2/organization/companies", func(*http.Request, []byte) (int, any) {
						return fixture.build(tc.status, "SOME_BACKEND_NAME")
					})
					stdout, stderr, code := run(t, server, "-o", "json", "companies", "list")
					if code != tc.code {
						t.Fatalf("HTTP %d must exit %d, got %d\n%s%s", tc.status, tc.code, code, stdout, stderr)
					}
					body := exitEnvelope(t, stdout)
					if body["reason"] != tc.reason || body["transient"] != tc.transient || body["code"] != float64(tc.code) {
						t.Fatalf("HTTP %d envelope disagrees with the contract: %v", tc.status, body)
					}
					if body["status"] != float64(tc.status) || body["api_error_name"] != "SOME_BACKEND_NAME" || body["required_permission"] != "SUPERUSER_REQUIRED" {
						t.Fatalf("HTTP %d envelope must carry status, error name and permission: %v", tc.status, body)
					}
					wantMessage := "backend rejected the request (HTTP " + strconv.Itoa(tc.status) + ", SOME_BACKEND_NAME, requires SUPERUSER_REQUIRED)"
					if body["message"] != wantMessage {
						t.Fatalf("message must be the fixed rejection text: %v", body["message"])
					}
					if !strings.HasPrefix(stderr, "Error: "+wantMessage+"\n") {
						t.Fatalf("stderr must lead with the fixed rejection text: %q", stderr)
					}
					if leaked := stdout + stderr; strings.Contains(leaked, "internal detail") || strings.Contains(leaked, "internal title") || strings.Contains(leaked, "internal message") || strings.Contains(leaked, "internal details") || strings.Contains(leaked, "causes") {
						t.Fatalf("backend free text leaked into output: %s", leaked)
					}
					hint, _ := body["try"].(string)
					if tc.status == http.StatusUnauthorized {
						if !strings.HasSuffix(hint, " auth login") || !strings.Contains(stderr, "Try: "+hint+"\n") {
							t.Fatalf("401 must hint auth login: %q %q", hint, stderr)
						}
					} else if hint != "" || strings.Contains(stderr, "Try:") {
						t.Fatalf("only 401 has a hint here: %q %q", hint, stderr)
					}
				})
			}
		})
	}
}

func TestAPICmdFocusDataUnavailable422EndToEnd(t *testing.T) {
	const (
		inspectionPath  = "/api/v2/cloud/recommendation-agent-operations/11111111-1111-4111-8111-111111111111/sources/focus-cost-attribution/inspection"
		sentinelCause   = "sentinel-cause-secret"
		sentinelTitle   = "sentinel-title-secret"
		sentinelMessage = "sentinel-message-secret"
		sentinelDetails = "sentinel-details-secret"
	)

	f, server := newFakeBackend(t)
	f.on("GET "+inspectionPath, func(r *http.Request, _ []byte) (int, any) {
		if got := r.URL.Query().Get("evidence_basis"); got != "persisted_generation" {
			t.Errorf("unexpected evidence_basis query: %q", got)
		}
		return http.StatusUnprocessableEntity, map[string]any{
			"meta": map[string]any{
				"resource": "focus_cost_attribution",
				"security": map[string]any{"required_permission": "UNKNOWN", "granted": false},
			},
			"data": map[string]any{
				"error": map[string]any{
					"api_code":       "API_E_422_FOCUS_DATA",
					"api_error_name": "focus_data_unavailable",
					"origin":         "JETSCALE",
					"causes":         []string{sentinelCause},
				},
				"error_title":   sentinelTitle,
				"error_message": sentinelMessage,
				"details":       sentinelDetails,
			},
		}
	})

	stdout, stderr, code := run(t, server, "api", inspectionPath+"?evidence_basis=persisted_generation")
	if code != ExitFailure {
		t.Fatalf("want exit %d, got %d\nstdout=%s\nstderr=%s", ExitFailure, code, stdout, stderr)
	}
	wantStderr := "Error: FOCUS cost data is not available for this resource (HTTP 422, focus_data_unavailable)\n" +
		"Try: check its FOCUS cost source with jetscale cost-sources list --company <company>, then jetscale accounts wait <account> --company <company> --for cost_focus\n"
	if stderr != wantStderr {
		t.Fatalf("stderr mismatch:\nwant:\n%s\ngot:\n%s", wantStderr, stderr)
	}
	for _, sentinel := range []string{sentinelCause, sentinelTitle, sentinelMessage, sentinelDetails} {
		if strings.Contains(stderr, sentinel) {
			t.Fatalf("sentinel %q leaked into stderr: %q", sentinel, stderr)
		}
	}
	raw, ok := decode(t, stdout).(map[string]any)
	if !ok || raw["data"] == nil || raw["meta"] == nil {
		t.Fatalf("jetscale api raw passthrough must remain unchanged: %s", stdout)
	}
}
