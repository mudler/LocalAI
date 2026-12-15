package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/pkg/httpclient"
)

// ErrGitHubOrgRequired is the error code of the login page when a GitHub
// sign-in is refused because the user is not an active member of any org in
// LOCALAI_GITHUB_ALLOWED_ORGS.
const ErrGitHubOrgRequired = "github_org_required"

// ErrGitHubOrgCheckFailed is the error code of the login page when GitHub
// could not tell whether the user is a member of an allowed org. The sign-in
// is refused: the check fails closed.
const ErrGitHubOrgCheckFailed = "github_org_check_failed"

// githubOrgScope lets the token read the org memberships of the user. It is
// requested only when allowed orgs are configured, so the consent screen of
// other deployments does not change.
const githubOrgScope = "read:org"

const defaultGitHubAPIURL = "https://api.github.com"

// normalizeGitHubOrgs trims and lower-cases org logins and drops empty and
// repeated names. GitHub org logins are case-insensitive.
func normalizeGitHubOrgs(orgs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, o := range orgs {
		o = strings.ToLower(strings.TrimSpace(o))
		if o == "" || seen[o] {
			continue
		}
		seen[o] = true
		out = append(out, o)
	}
	return out
}

// errGitHubNotMember means GitHub answered and the user is not an active
// member of the org.
var errGitHubNotMember = errors.New("not an active member")

// checkGitHubOrgMembership returns nil when the user of accessToken is an
// active member of at least one of orgs. It uses
// GET /user/memberships/orgs/{org}, which also sees private memberships, and
// accepts only state "active": a pending invitation is not membership.
//
// It returns errGitHubNotMember when GitHub said no for every org (404, a
// pending state, or 403 when the org restricts OAuth app access and has not
// approved this app). Any other failure is returned as is, so the caller can
// tell "not a member" from "could not check".
func checkGitHubOrgMembership(ctx context.Context, apiURL, accessToken string, orgs []string) error {
	client := httpclient.NewWithTimeout(10 * time.Second)
	var checkErr error
	for _, org := range orgs {
		err := githubOrgMember(ctx, client, apiURL, accessToken, org)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errGitHubNotMember) {
			checkErr = errors.Join(checkErr, err)
		}
	}
	if checkErr != nil {
		return checkErr
	}
	return errGitHubNotMember
}

func githubOrgMember(ctx context.Context, client *http.Client, apiURL, accessToken, org string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/user/memberships/orgs/"+url.PathEscape(org), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("org %s: %w", org, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("org %s: %w", org, err)
	}

	switch resp.StatusCode {
	case http.StatusOK:
		var m struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(body, &m); err != nil {
			return fmt.Errorf("org %s: %w", org, err)
		}
		if m.State != "active" {
			return fmt.Errorf("org %s: membership state %q: %w", org, m.State, errGitHubNotMember)
		}
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("org %s: %w", org, errGitHubNotMember)
	case http.StatusForbidden:
		// GitHub answers 403 when the org restricts OAuth app access and has
		// not approved this app. The user cannot be proven a member.
		xlog.Warn("GitHub refused the org membership check; if the org restricts OAuth app access, an org owner must approve this OAuth app",
			"org", org, "body", strings.TrimSpace(string(body)))
		return fmt.Errorf("org %s: forbidden: %w", org, errGitHubNotMember)
	default:
		return fmt.Errorf("org %s: unexpected status %d", org, resp.StatusCode)
	}
}
