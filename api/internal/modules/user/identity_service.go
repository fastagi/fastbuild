package user

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fastagi/fastbuild/api/internal/domain"
	auditstarter "github.com/fastagi/fastbuild/api/internal/modules/audit"
)

// Lengths of the columns that hold what a provider says about a person.
const (
	maxIdentitySubjectLength = 255
	maxIdentityEmailLength   = 100
	maxIdentityNameLength    = 50
	maxIdentityLabelLength   = 100

	// maxListedIdentities is above what an account can reach: one connection per provider, plus the
	// identities that sign-in linked by address.
	maxListedIdentities = 100
)

// IdentityResponse is one account at a sign-in provider that can enter this account. It carries no
// subject and no full address.
type IdentityResponse struct {
	ID           uint   `json:"id"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	ProviderKind string `json:"provider_kind"`
	// Available is false when the deployment no longer offers the provider.
	Available  bool       `json:"available"`
	Label      string     `json:"label"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// StartConnect starts adding an identity to the account behind a session. The route requires recent
// authentication; the state then binds completion to the same account, session, and browser.
func (s *ssoService) StartConnect(
	ctx context.Context,
	userID uint,
	sessionID string,
	req *SSOOIDCStartRequest,
) (*SSOOIDCStartResponse, error) {
	if userID == 0 || sessionID == "" {
		return nil, domain.ErrAuthenticationRequired
	}
	return s.start(ctx, req, ssoPurposeConnect, userID, sessionID)
}

// FinishConnect stores the identity. The address the provider reports plays no part: being signed in
// here and there at the same time is the proof. Connecting an identity the account already has
// succeeds and changes nothing.
func (s *ssoService) FinishConnect(
	ctx context.Context,
	userID uint,
	sessionID string,
	req *SSOOIDCCallbackRequest,
) (*IdentityResponse, error) {
	if s == nil || s.repo == nil || s.oidcClient == nil {
		return nil, domain.ErrServiceUnavailable
	}
	now := s.currentTime()
	provider, identity, err := s.finish(ctx, req, ssoPurposeConnect, userID, sessionID, now)
	var connected *UserIdentityPO
	if err == nil {
		record := newIdentityRecord(provider.Slug, identity, now)
		record.UserID = userID
		connected, err = s.repo.ConnectIdentity(ctx, record, sessionID, now)
	}
	recordIdentityChange(ctx, "identity_connect", connected, provider.Slug, err)
	if err != nil {
		return nil, err
	}
	return s.newIdentityResponse(connected), nil
}

// ListIdentities returns the account's identities.
func (s *ssoService) ListIdentities(ctx context.Context, userID uint) ([]*IdentityResponse, error) {
	if s == nil || s.repo == nil {
		return nil, domain.ErrServiceUnavailable
	}
	records, err := s.repo.ListIdentities(ctx, userID, maxListedIdentities)
	if err != nil {
		return nil, err
	}
	identities := make([]*IdentityResponse, 0, len(records))
	for index := range records {
		identities = append(identities, s.newIdentityResponse(&records[index]))
	}
	return identities, nil
}

// Disconnect removes an identity unless accountAccess finds no other way to sign in. Sessions stay:
// they do not record which credential opened them, and the person can end them in the session list.
func (s *ssoService) Disconnect(ctx context.Context, userID, id uint) error {
	if s == nil || s.repo == nil {
		return domain.ErrServiceUnavailable
	}
	removed, err := s.repo.DisconnectIdentity(ctx, userID, id, s.access.requireWayIn)
	if removed == nil {
		removed = &UserIdentityPO{ID: id}
	}
	recordIdentityChange(ctx, "identity_disconnect", removed, removed.ProviderSlug, err)
	return err
}

func (s *ssoService) newIdentityResponse(record *UserIdentityPO) *IdentityResponse {
	response := &IdentityResponse{
		ID:           record.ID,
		Provider:     record.ProviderSlug,
		ProviderName: record.ProviderSlug,
		ProviderKind: "oidc",
		Label:        record.Label,
		CreatedAt:    record.CreatedAt,
		LastUsedAt:   record.LastUsedAt,
	}
	if response.Label == "" {
		response.Label = maskEmail(record.Email)
	}
	for _, provider := range s.ordered {
		if provider.Slug == record.ProviderSlug {
			response.Available = true
			response.ProviderName, response.ProviderKind = provider.Name, provider.Kind
		}
	}
	return response
}

func newIdentityRecord(providerSlug string, identity *OIDCVerifiedIdentity, now time.Time) *UserIdentityPO {
	return &UserIdentityPO{
		ProviderSlug: providerSlug,
		Subject:      identity.Subject,
		Email:        identity.Email,
		Label:        identity.Label,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

// recordIdentityChange audits without the subject or the address.
func recordIdentityChange(ctx context.Context, operation string, record *UserIdentityPO, provider string, err error) {
	change := auditstarter.Change{
		TargetType: "identity",
		Result:     domain.AuditResultSuccess,
		Metadata:   map[string]any{"operation": operation},
	}
	if provider != "" {
		change.Metadata["provider"] = provider
	}
	if record != nil && record.ID != 0 {
		change.TargetID = strconv.FormatUint(uint64(record.ID), 10)
	}
	if err != nil {
		change.Result = domain.AuditResultFailure
	}
	auditstarter.RecordChange(ctx, change)
}

// maskEmail keeps enough of an address for its owner to recognize it. Anything else is empty.
func maskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 {
		return ""
	}
	first := []rune(email[:at])[0]
	return string(first) + "***" + email[at:]
}

// cleanIdentityEmail normalizes an address from a provider. One that does not look like an address
// or does not fit the column counts as missing.
func cleanIdentityEmail(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	at := strings.LastIndex(value, "@")
	if at <= 0 || at == len(value)-1 || len(value) > maxIdentityEmailLength ||
		strings.ContainsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
		return ""
	}
	return value
}

// cleanIdentityText drops control and formatting characters and bounds the length in characters.
func cleanIdentityText(value string, limit int) string {
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, value))
	if runes := []rune(value); len(runes) > limit {
		value = strings.TrimSpace(string(runes[:limit]))
	}
	return value
}
