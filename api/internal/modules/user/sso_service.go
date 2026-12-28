package user

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	auditstarter "github.com/fastagi/fastbuild/api/internal/modules/audit"
)

// SSOProviderSummary is the public metadata for one enabled provider.
// It deliberately never exposes client_secret or internal endpoints.
type SSOProviderSummary struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	// Kind is google, github, or microsoft for a built-in provider and oidc for a configured one.
	Kind string `json:"kind"`
}

// SSOOIDCStartRequest initiates an OIDC PKCE authorization flow.
type SSOOIDCStartRequest struct {
	Provider    string `json:"provider" binding:"required,max=64"`
	RedirectURI string `json:"redirect_uri" binding:"max=512"`
}

// SSOOIDCStartResponse returns the authorization URL and single-use state token. BrowserToken stays
// with the browser that started the flow and never appears in a URL; completing the flow needs both.
type SSOOIDCStartResponse struct {
	AuthorizeURL string `json:"authorize_url"`
	State        string `json:"state"`
	BrowserToken string `json:"browser_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

// SSOOIDCCallbackRequest completes an OIDC authorization callback.
type SSOOIDCCallbackRequest struct {
	Provider string `json:"provider" binding:"required,max=64"`
	Code     string `json:"code" binding:"required,max=2048"`
	State    string `json:"state" binding:"required,max=256"`
	// BrowserToken proves that the browser finishing the flow is the one that started it.
	BrowserToken string `json:"browser_token" binding:"required,max=256"`
}

// SSOService owns sign-in through identity providers and the identities connected to an account.
type SSOService interface {
	ListProviders(ctx context.Context) []SSOProviderSummary
	StartOIDC(ctx context.Context, req *SSOOIDCStartRequest) (*SSOOIDCStartResponse, error)
	CallbackOIDC(ctx context.Context, req *SSOOIDCCallbackRequest) (*UserLoginResponse, error)
	StartConnect(ctx context.Context, userID uint, sessionID string, req *SSOOIDCStartRequest) (*SSOOIDCStartResponse, error)
	FinishConnect(ctx context.Context, userID uint, sessionID string, req *SSOOIDCCallbackRequest) (*IdentityResponse, error)
	ListIdentities(ctx context.Context, userID uint) ([]*IdentityResponse, error)
	Disconnect(ctx context.Context, userID, id uint) error
}

type ssoService struct {
	repo        ssoRepository
	users       userRepository
	sessions    authenticationSessionIssuer
	mfa         MFAService
	oidcClient  OIDCClient
	credentials *CredentialRevocationPolicy
	access      *accountAccess
	providers   map[string]config.SSOOIDCProviderConfig
	ordered     []SSOProviderSummary
	stateTTL    time.Duration
	now         func() time.Time
	randomBytes func(int) ([]byte, error)
}

var _ SSOService = (*ssoService)(nil)

// NewSSOService constructs the OIDC SSO service with fail-closed provider indexing.
func NewSSOService(
	repo ssoRepository,
	users userRepository,
	sessions authenticationSessionIssuer,
	mfa MFAService,
	oidcClient OIDCClient,
	credentials *CredentialRevocationPolicy,
	access *accountAccess,
	cfg *config.Config,
) *ssoService {
	stateTTL := config.DefaultAuthenticationSSOOIDCStateTTL
	providers := make(map[string]config.SSOOIDCProviderConfig)
	ordered := make([]SSOProviderSummary, 0)

	if cfg != nil {
		if cfg.Authentication.SSOOIDCStateTTL > 0 {
			stateTTL = cfg.Authentication.SSOOIDCStateTTL
		}
		for _, p := range cfg.Authentication.SignInProviders() {
			slug := strings.TrimSpace(strings.ToLower(p.Slug))
			if slug == "" {
				continue
			}
			p.Slug = slug
			providers[slug] = p
			kind := string(p.Kind)
			if p.Kind == config.SSOProviderGeneric {
				kind = "oidc"
			}
			ordered = append(ordered, SSOProviderSummary{Slug: p.Slug, Name: p.Name, Kind: kind})
		}
	}

	return &ssoService{
		repo:        repo,
		users:       users,
		sessions:    sessions,
		mfa:         mfa,
		credentials: credentials,
		access:      access,
		oidcClient:  oidcClient,
		providers:   providers,
		ordered:     ordered,
		stateTTL:    stateTTL,
		now:         time.Now,
		randomBytes: crypto.GenerateKey,
	}
}

func (s *ssoService) ListProviders(_ context.Context) []SSOProviderSummary {
	if s == nil || len(s.ordered) == 0 {
		return []SSOProviderSummary{}
	}
	out := make([]SSOProviderSummary, len(s.ordered))
	copy(out, s.ordered)
	return out
}

func (s *ssoService) StartOIDC(ctx context.Context, req *SSOOIDCStartRequest) (*SSOOIDCStartResponse, error) {
	return s.start(ctx, req, ssoPurposeSignIn, 0, "")
}

// start stores a flow bound to its purpose and to the browser token it returns, and for a connect
// flow to the account and session as well.
func (s *ssoService) start(
	ctx context.Context,
	req *SSOOIDCStartRequest,
	purpose ssoPurpose,
	userID uint,
	sessionID string,
) (*SSOOIDCStartResponse, error) {
	if s == nil || s.repo == nil || s.oidcClient == nil || s.randomBytes == nil {
		return nil, domain.ErrServiceUnavailable
	}
	provider, ok := s.lookupProvider(req.Provider)
	if !ok {
		return nil, domain.ErrSSOProviderNotFound
	}

	redirectURI, err := resolveAllowedRedirectURI(provider, req.RedirectURI)
	if err != nil {
		return nil, err
	}

	authEndpoint, err := s.oidcClient.ResolveAuthorizationEndpoint(ctx, provider)
	if err != nil {
		return nil, domain.ErrSSOExchangeFailed
	}

	idBytes, err := s.randomBytes(ssoStateIDBytes)
	if err != nil {
		return nil, fmt.Errorf("generate SSO state ID: %w", err)
	}
	stateBytes, err := s.randomBytes(ssoStateTokenBytes)
	if err != nil {
		return nil, fmt.Errorf("generate SSO state: %w", err)
	}
	nonceBytes, err := s.randomBytes(ssoNonceBytes)
	if err != nil {
		return nil, fmt.Errorf("generate SSO nonce: %w", err)
	}
	browserBytes, err := s.randomBytes(ssoStateTokenBytes)
	if err != nil {
		return nil, fmt.Errorf("generate SSO browser token: %w", err)
	}
	codeVerifier, codeChallenge, err := generatePKCES256()
	if err != nil {
		return nil, err
	}

	now := s.currentTime()
	state := base64.RawURLEncoding.EncodeToString(stateBytes)
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes)
	browserToken := base64.RawURLEncoding.EncodeToString(browserBytes)

	record := &SSOOIDCStatePO{
		ID:           base64.RawURLEncoding.EncodeToString(idBytes),
		ProviderSlug: provider.Slug,
		StateHash:    crypto.SHA256Hex(state),

		BrowserTokenHash: crypto.SHA256Hex(browserToken),
		Purpose:          string(purpose),

		Nonce:        nonce,
		CodeVerifier: codeVerifier,
		RedirectURI:  redirectURI,
		ExpiresAt:    now.Add(s.stateTTL),
		CreatedAt:    now,
	}
	if purpose == ssoPurposeConnect {
		record.UserID, record.SessionID = &userID, &sessionID
	}
	if createErr := s.repo.CreateOIDCState(ctx, record); createErr != nil {
		return nil, createErr
	}

	authorizeURL, err := buildOIDCAuthorizeURL(authEndpoint, provider, redirectURI, state, nonce, codeChallenge, purpose)
	if err != nil {
		return nil, domain.ErrSSOExchangeFailed
	}
	return &SSOOIDCStartResponse{
		AuthorizeURL: authorizeURL,
		State:        state,
		BrowserToken: browserToken,
		ExpiresIn:    int64(s.stateTTL / time.Second),
	}, nil
}

// finish spends the state, redeems the code, and returns who the provider says signed in.
func (s *ssoService) finish(
	ctx context.Context,
	req *SSOOIDCCallbackRequest,
	purpose ssoPurpose,
	userID uint,
	sessionID string,
	now time.Time,
) (config.SSOOIDCProviderConfig, *OIDCVerifiedIdentity, error) {
	provider, ok := s.lookupProvider(req.Provider)
	if !ok {
		return provider, nil, domain.ErrSSOProviderNotFound
	}
	state, err := s.repo.ConsumeOIDCState(ctx, ssoStateKey{
		ProviderSlug:     provider.Slug,
		StateHash:        crypto.SHA256Hex(strings.TrimSpace(req.State)),
		BrowserTokenHash: crypto.SHA256Hex(strings.TrimSpace(req.BrowserToken)),
		Purpose:          purpose,
		UserID:           userID,
		SessionID:        sessionID,
	}, now)
	if err != nil {
		return provider, nil, err
	}
	identity, err := s.oidcClient.ExchangeAndVerify(
		ctx, provider, strings.TrimSpace(req.Code), state.CodeVerifier, state.Nonce, state.RedirectURI,
	)
	if err != nil {
		// The reason names the failed check and never holds a code, a token, or an address.
		slog.WarnContext(ctx, "user.sso_exchange_failed", "provider", provider.Slug, "reason", err.Error())
		return provider, nil, domain.ErrSSOExchangeFailed
	}
	if identity == nil || strings.TrimSpace(identity.Subject) == "" || len(identity.Subject) > maxIdentitySubjectLength {
		return provider, nil, domain.ErrSSOExchangeFailed
	}
	cleaned := *identity
	cleaned.Email = cleanIdentityEmail(identity.Email)
	cleaned.EmailVerified = identity.EmailVerified && cleaned.Email != "" && !provider.DisableEmailLinking
	cleaned.Name = cleanIdentityText(identity.Name, maxIdentityNameLength)
	cleaned.Label = cleanIdentityText(identity.Label, maxIdentityLabelLength)
	return provider, &cleaned, nil
}

func (s *ssoService) CallbackOIDC(ctx context.Context, req *SSOOIDCCallbackRequest) (*UserLoginResponse, error) {
	if s == nil || s.repo == nil || s.users == nil || s.sessions == nil || s.oidcClient == nil {
		return nil, domain.ErrServiceUnavailable
	}
	now := s.currentTime()
	provider, identity, err := s.finish(ctx, req, ssoPurposeSignIn, 0, "", now)
	if err != nil {
		return nil, err
	}
	link, err := s.resolveOrProvisionUser(ctx, provider.Slug, identity, now)
	if errors.Is(err, errIdentityConflict) {
		// Another callback for the same person finished first, so its account is there now.
		link, err = s.resolveOrProvisionUser(ctx, provider.Slug, identity, now)
	}
	if errors.Is(err, errIdentityConflict) {
		// The address belongs to an account that cannot be found, such as a deleted one.
		return nil, domain.ErrSSOLinkRequired
	}
	if err != nil {
		return nil, err
	}

	mfaEnabled := false
	if s.mfa != nil {
		if mfaEnabled, err = s.mfa.IsMFAEnabled(ctx, link.UserID); err != nil {
			return nil, err
		}
	}
	var user *domain.User
	var issued *IssuedAuthenticationSession
	err = s.repo.UseIdentity(ctx, link, now, func(ctx context.Context, account *domain.User) (issueErr error) {
		user = account
		if !mfaEnabled {
			issued, issueErr = s.sessions.Issue(ctx, account, domain.SessionAudienceUser)
		}
		return issueErr
	})
	if err != nil {
		return nil, err
	}
	if mfaEnabled {
		challengeToken, expiresIn, challengeErr := s.mfa.CreateChallenge(ctx, user.ID, mfaChallengeFlowSession)
		if challengeErr != nil {
			return nil, challengeErr
		}
		return &UserLoginResponse{
			MFARequired:        true,
			ChallengeToken:     challengeToken,
			ChallengeExpiresIn: expiresIn,
			Method:             mfaMethodTOTP,
		}, nil
	}
	if recordErr := s.users.RecordLogin(ctx, user.ID, now); recordErr != nil {
		// Non-fatal: login timestamp update failure must not invalidate a verified session.
		slog.WarnContext(ctx, "user.last_login_update_failed", "user_id", user.ID, "err", recordErr)
	}

	return &UserLoginResponse{
		AccessToken: issued.AccessToken,
		TokenType:   issued.TokenType,
		ExpiresIn:   issued.ExpiresIn,
		User:        user,
	}, nil
}

// resolveOrProvisionUser returns the link between the identity and its account, creating the link,
// or the account and the link, on the first sign-in.
//
// Only an address the provider vouches for may lead to an existing account. Any other address that
// already has one gets ErrSSOLinkRequired, which names neither the address nor the account: its
// owner signs in the usual way and connects the identity.
func (s *ssoService) resolveOrProvisionUser(
	ctx context.Context,
	providerSlug string,
	identity *OIDCVerifiedIdentity,
	now time.Time,
) (*UserIdentityPO, error) {
	existingLink, err := s.repo.FindUserIdentity(ctx, providerSlug, identity.Subject)
	if err != nil || existingLink != nil {
		return existingLink, err
	}
	if identity.Email == "" {
		return nil, domain.ErrSSOEmailRequired
	}
	existingUser, err := s.users.FindByEmail(ctx, identity.Email)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil && existingUser != nil && !identity.EmailVerified {
		return nil, domain.ErrSSOLinkRequired
	}
	passwordHash, err := s.unusablePasswordHash()
	if err != nil {
		return nil, err
	}
	link := newIdentityRecord(providerSlug, identity, now)

	if existingUser != nil {
		// The provider proves who holds the address; the local account may predate that proof.
		link.UserID = existingUser.ID
		discarded, linkErr := s.repo.LinkExistingUser(ctx, link, passwordHash, now, s.credentials.Revoke)
		if linkErr != nil {
			return nil, linkErr
		}
		operation := "sso_link"
		if discarded {
			operation = "sso_link_reset_unverified_credentials"
		}
		auditstarter.RecordChange(ctx, auditstarter.Change{
			TargetType: "user",
			TargetID:   auditUserID(existingUser.ID),
			Result:     domain.AuditResultSuccess,
			Metadata:   map[string]any{"operation": operation, "provider": providerSlug},
		})
		return link, nil
	}

	// JIT-provision a new active account with an unguessable random password hash.
	suffixBytes, err := s.randomBytes(8)
	if err != nil {
		return nil, fmt.Errorf("generate SSO username suffix: %w", err)
	}
	newUser := &domain.User{
		Username: "sso_" + hex.EncodeToString(suffixBytes),
		Email:    identity.Email,
		Password: passwordHash,
		Nickname: identity.Name,
		Status:   1,
	}
	if err := s.repo.ProvisionUser(ctx, newUser, link, identity.EmailVerified); err != nil {
		return nil, err
	}
	return link, nil
}

// unusablePasswordHash returns the hash of a random secret nobody holds, so the account cannot be
// entered with a password until its holder sets one through a reset.
func (s *ssoService) unusablePasswordHash() (string, error) {
	secret, err := s.randomBytes(32)
	if err != nil {
		return "", fmt.Errorf("generate SSO random password: %w", err)
	}
	hashed, err := bcrypt.GenerateFromPassword(secret, bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash SSO random password: %w", err)
	}
	return string(hashed), nil
}

func (s *ssoService) lookupProvider(slug string) (config.SSOOIDCProviderConfig, bool) {
	if s == nil {
		return config.SSOOIDCProviderConfig{}, false
	}
	p, ok := s.providers[strings.TrimSpace(strings.ToLower(slug))]
	return p, ok
}

func resolveAllowedRedirectURI(provider config.SSOOIDCProviderConfig, requested string) (string, error) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" {
		return provider.RedirectURI, nil
	}
	if trimmed == provider.RedirectURI || slices.Contains(provider.AllowedRedirectURIs, trimmed) {
		return trimmed, nil
	}
	return "", domain.ErrInvalidInput
}

func buildOIDCAuthorizeURL(
	authEndpoint string,
	provider config.SSOOIDCProviderConfig,
	redirectURI string,
	state string,
	nonce string,
	codeChallenge string,
	purpose ssoPurpose,
) (string, error) {
	parsed, err := url.Parse(authEndpoint)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid authorization endpoint")
	}
	scopes := provider.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "email", "profile"}
	}
	q := parsed.Query()
	q.Set("client_id", provider.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	if provider.Kind != config.SSOProviderGitHub {
		q.Set("response_type", "code")
		q.Set("nonce", nonce)
	}
	if purpose == ssoPurposeConnect && provider.Kind != config.SSOProviderGeneric {
		// The browser may hold several accounts of the provider, and connecting the wrong one gives
		// it a way in. All three built-in providers document this value.
		q.Set("prompt", "select_account")
	}
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func (s *ssoService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}
