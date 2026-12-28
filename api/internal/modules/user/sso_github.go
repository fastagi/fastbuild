package user

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

// GitHub signs users in with plain OAuth 2: there is no ID token, no nonce, and no signature. What
// proves the identity is that the code was redeemed with the client secret and the PKCE verifier of
// a flow this service started, and that the profile was read from GitHub with the resulting token.

type githubTokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
}

type githubUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Name  string `json:"name"`
}

type githubEmail struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// exchangeGitHub redeems the code and reads who authorized it. The access token lives only in this
// call: it is never stored, logged, or returned.
func (c *httpOIDCClient) exchangeGitHub(
	ctx context.Context,
	provider config.SSOOIDCProviderConfig,
	code, codeVerifier, redirectURI string,
) (*OIDCVerifiedIdentity, error) {
	form := url.Values{
		"client_id":     {provider.ClientID},
		"client_secret": {provider.ClientSecret},
		"code":          {code},
		"code_verifier": {codeVerifier},
		"redirect_uri":  {redirectURI},
	}
	var token githubTokenResponse
	// GitHub reports a bad code as an error document, which decodes to an empty token.
	if err := c.postForm(ctx, provider.TokenEndpoint, form, &token); err != nil {
		return nil, fmt.Errorf("GitHub token exchange: %w", err)
	}
	if token.AccessToken == "" || !strings.EqualFold(token.TokenType, "bearer") {
		return nil, fmt.Errorf("GitHub token response carried no bearer token")
	}

	var profile githubUser
	if _, err := c.getGitHub(ctx, provider.APIEndpoint+"/user", token.AccessToken, &profile); err != nil {
		return nil, fmt.Errorf("GitHub user: %w", err)
	}
	if profile.ID <= 0 {
		return nil, fmt.Errorf("GitHub user has no ID")
	}
	identity := &OIDCVerifiedIdentity{
		// The login can be renamed and then taken by someone else; the numeric ID cannot.
		Subject: strconv.FormatInt(profile.ID, 10),
		Name:    strings.TrimSpace(profile.Name),
		Label:   strings.TrimSpace(profile.Login),
	}

	var emails []githubEmail
	status, err := c.getGitHub(ctx, provider.APIEndpoint+"/user/emails?per_page=100", token.AccessToken, &emails)
	if status == http.StatusForbidden || status == http.StatusNotFound {
		// The person withheld the email permission. A linked identity still signs in without it.
		return identity, nil
	}
	if err != nil {
		return nil, fmt.Errorf("GitHub emails: %w", err)
	}
	for _, email := range emails {
		if email.Primary && email.Verified {
			identity.Email = strings.ToLower(strings.TrimSpace(email.Email))
			identity.EmailVerified = true
			break
		}
	}
	return identity, nil
}

func (c *httpOIDCClient) getGitHub(ctx context.Context, endpoint, accessToken string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	return c.doJSON(req, out)
}
