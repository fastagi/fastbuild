package user

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	auditstarter "github.com/fastagi/fastbuild/api/internal/modules/audit"
)

const (
	// passkeyUserHandleBytes is the length WebAuthn recommends for a random user handle.
	passkeyUserHandleBytes = 64
	maxPasskeyNameLength   = 64
	defaultPasskeyName     = "Passkey"
)

// errPasskeyRejected is the internal form of every failed proof. Each flow turns it into its own
// public error, so callers never learn which check failed.
var errPasskeyRejected = errors.New("passkey was rejected")

// knownPasskeyTransports are the values stored from what a client claims about an authenticator.
var knownPasskeyTransports = []string{"ble", "cable", "hybrid", "internal", "nfc", "smart-card", "usb"}

// PasskeyService owns WebAuthn ceremonies and the passkeys of an account. Signature, origin,
// relying-party, and user-verification checks are done by the go-webauthn library; this service
// owns who may start a ceremony, that it is used once, and what a proven passkey is worth.
type PasskeyService struct {
	repo         *repository
	sessions     *SessionService
	access       *accountAccess
	relyingParty *webauthn.WebAuthn
	challengeTTL time.Duration
	maxPerUser   int
}

// NewPasskeyService builds the service. Without a relying-party ID passkeys are off: Enabled
// reports false and every other operation returns ErrPasskeysDisabled.
func NewPasskeyService(
	repo *repository,
	sessions *SessionService,
	access *accountAccess,
	cfg *config.Config,
) (*PasskeyService, error) {
	service := &PasskeyService{repo: repo, sessions: sessions, access: access}
	if cfg == nil || cfg.Authentication.Passkey.RPID == "" {
		return service, nil
	}
	policy := cfg.Authentication.Passkey
	if policy.ChallengeTTL <= 0 {
		policy.ChallengeTTL = config.DefaultAuthenticationPasskeyChallengeTTL
	}
	if policy.MaxPerUser <= 0 {
		policy.MaxPerUser = config.DefaultAuthenticationPasskeysPerUser
	}
	service.challengeTTL = policy.ChallengeTTL
	service.maxPerUser = min(policy.MaxPerUser, config.MaxAuthenticationPasskeysPerUser)
	timeout := webauthn.TimeoutConfig{Timeout: policy.ChallengeTTL, TimeoutUVD: policy.ChallengeTTL}
	relyingParty, err := webauthn.New(&webauthn.Config{
		RPID:                  policy.RPID,
		RPDisplayName:         policy.RPName,
		RPOrigins:             policy.Origins,
		AttestationPreference: protocol.PreferNoAttestation,
		Timeouts:              webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
		// Password managers return extension outputs nobody asked for. None is read here.
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
	})
	if err != nil {
		return nil, fmt.Errorf("configure passkeys: %w", err)
	}
	service.relyingParty = relyingParty
	return service, nil
}

// Enabled reports whether passkeys are configured.
func (s *PasskeyService) Enabled() bool {
	return s != nil && s.relyingParty != nil
}

func (s *PasskeyService) requireEnabled() error {
	if !s.Enabled() {
		return domain.ErrPasskeysDisabled
	}
	if s.repo == nil || s.sessions == nil {
		return domain.ErrServiceUnavailable
	}
	return nil
}

// passkeyUser adapts an account to the library. Its ID is the random handle, never the account ID.
type passkeyUser struct {
	handle  []byte
	account *domain.User
	records []PasskeyCredentialPO
}

var _ webauthn.User = (*passkeyUser)(nil)

func (u *passkeyUser) WebAuthnID() []byte   { return u.handle }
func (u *passkeyUser) WebAuthnName() string { return u.account.Email }
func (u *passkeyUser) WebAuthnDisplayName() string {
	if u.account.Nickname != "" {
		return u.account.Nickname
	}
	return u.account.Username
}

func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential {
	credentials := make([]webauthn.Credential, 0, len(u.records))
	for index := range u.records {
		record := &u.records[index]
		credentials = append(credentials, webauthn.Credential{
			ID:        record.CredentialID,
			PublicKey: record.PublicKey,
			Transport: passkeyTransports(record.Transports),
			Flags: webauthn.CredentialFlags{
				UserPresent:    true,
				UserVerified:   true,
				BackupEligible: record.BackupEligible,
				BackupState:    record.BackupState,
			},
			Authenticator: webauthn.Authenticator{SignCount: uint32(record.SignCount)}, //nolint:gosec // written from a uint32
		})
	}
	return credentials
}

func (u *passkeyUser) find(credentialID []byte) *PasskeyCredentialPO {
	for index := range u.records {
		if slices.Equal(u.records[index].CredentialID, credentialID) {
			return &u.records[index]
		}
	}
	return nil
}

// ============================================================================
// Registration and management
// ============================================================================

// BeginRegistration starts adding a passkey to the account behind a session. The route requires
// recent authentication; the challenge then binds completion to the same account and session.
func (s *PasskeyService) BeginRegistration(
	ctx context.Context,
	userID uint,
	sessionID string,
) (*PasskeyRegistrationOptionsResponse, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	now := s.sessions.currentTime()
	candidate, err := s.sessions.randomBytes(passkeyUserHandleBytes)
	if err != nil {
		return nil, fmt.Errorf("generate passkey user handle: %w", err)
	}
	if _, err = s.repo.ensurePasskeyUserHandle(ctx, userID, candidate, now); err != nil {
		return nil, err
	}
	user, err := s.loadPasskeyUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(user.records) >= s.maxPerUser {
		return nil, domain.ErrPasskeyLimitReached
	}

	options, session, err := s.relyingParty.BeginRegistration(user,
		webauthn.WithCredentialParameters(webauthn.CredentialParametersRecommendedL3()),
		webauthn.WithExclusions(webauthn.Credentials(user.WebAuthnCredentials()).CredentialDescriptors()),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(),
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("begin passkey registration: %w", err)
	}
	challenge, err := s.storeChallenge(ctx, passkeyPurposeRegister, userID, sessionID, session, now)
	if err != nil {
		return nil, err
	}
	return &PasskeyRegistrationOptionsResponse{PasskeyChallenge: *challenge, PublicKey: options.Response}, nil
}

// FinishRegistration verifies the new credential and stores it.
func (s *PasskeyService) FinishRegistration(
	ctx context.Context,
	userID uint,
	sessionID string,
	req *PasskeyRegistrationRequest,
) (*PasskeyResponse, error) {
	record, err := s.finishRegistration(ctx, userID, sessionID, req)
	recordPasskeyChange(ctx, "passkey_register", passkeyRecordID(record), err)
	if errors.Is(err, errPasskeyRejected) {
		return nil, domain.ErrPasskeyVerificationFailed
	}
	if err != nil {
		return nil, err
	}
	return newPasskeyResponse(record), nil
}

func (s *PasskeyService) finishRegistration(
	ctx context.Context,
	userID uint,
	sessionID string,
	req *PasskeyRegistrationRequest,
) (*PasskeyCredentialPO, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	name := cleanPasskeyName(req.Name)
	if name == "" {
		name = defaultPasskeyName
		if device := sessionDeviceFromContext(ctx); device != nil {
			name = *device
		}
	}
	now := s.sessions.currentTime()
	session, err := s.consumeChallenge(ctx, req.ChallengeToken, passkeyPurposeRegister, userID, sessionID, now)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		return nil, rejectPasskey(ctx, "registration", err)
	}

	var record *PasskeyCredentialPO
	err = s.repo.withLockedAccount(ctx, userID, func(ctx context.Context) error {
		// Password reset, disabling, and deletion revoke sessions under the same lock, so a
		// registration that was in flight cannot add a passkey after them.
		if activeErr := s.repo.verifySession(ctx, sessionID, now); activeErr != nil {
			return activeErr
		}
		user, loadErr := s.loadPasskeyUser(ctx, userID)
		if loadErr != nil {
			return loadErr
		}
		credential, verifyErr := s.relyingParty.CreateCredential(user, *session, parsed)
		if verifyErr != nil {
			return rejectPasskey(ctx, "registration", verifyErr)
		}
		if !credential.Flags.UserVerified {
			return errPasskeyRejected
		}
		if len(user.records) >= s.maxPerUser {
			return domain.ErrPasskeyLimitReached
		}
		created := newPasskeyRecord(userID, name, credential, now)
		if createErr := s.repo.createPasskey(ctx, created); createErr != nil {
			return createErr
		}
		record = created
		return nil
	})
	if err != nil {
		return nil, err
	}
	return record, nil
}

// List returns the account's passkeys.
func (s *PasskeyService) List(ctx context.Context, userID uint) ([]*PasskeyResponse, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	records, err := s.repo.listPasskeys(ctx, userID, config.MaxAuthenticationPasskeysPerUser)
	if err != nil {
		return nil, err
	}
	passkeys := make([]*PasskeyResponse, 0, len(records))
	for index := range records {
		passkeys = append(passkeys, newPasskeyResponse(&records[index]))
	}
	return passkeys, nil
}

// Rename changes the label of one of the account's passkeys.
func (s *PasskeyService) Rename(ctx context.Context, userID, id uint, name string) (*PasskeyResponse, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	name = cleanPasskeyName(name)
	if name == "" {
		return nil, domain.ErrInvalidInput
	}
	record, err := s.repo.renamePasskey(ctx, userID, id, name, s.sessions.currentTime())
	recordPasskeyChange(ctx, "passkey_rename", id, err)
	if err != nil {
		return nil, err
	}
	return newPasskeyResponse(record), nil
}

// Delete removes one of the account's passkeys. The last one may go too, as long as accountAccess
// still finds another way to sign in.
func (s *PasskeyService) Delete(ctx context.Context, userID, id uint) error {
	if err := s.requireEnabled(); err != nil {
		return err
	}
	err := s.repo.deletePasskey(ctx, userID, id, s.access.requireWayIn)
	recordPasskeyChange(ctx, "passkey_delete", id, err)
	return err
}

// ============================================================================
// Sign-in
// ============================================================================

// BeginSignIn starts a sign-in without asking who is signing in, so the answer has the same shape
// for everyone and names no credential.
func (s *PasskeyService) BeginSignIn(ctx context.Context) (*PasskeyAssertionOptionsResponse, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	options, session, err := s.relyingParty.BeginDiscoverableLogin(
		webauthn.WithUserVerification(protocol.VerificationRequired),
	)
	if err != nil {
		return nil, fmt.Errorf("begin passkey sign-in: %w", err)
	}
	challenge, err := s.storeChallenge(ctx, passkeyPurposeSignIn, 0, "", session, s.sessions.currentTime())
	if err != nil {
		return nil, err
	}
	return &PasskeyAssertionOptionsResponse{PasskeyChallenge: *challenge, PublicKey: options.Response}, nil
}

// SignIn exchanges a passkey for a browser session.
func (s *PasskeyService) SignIn(ctx context.Context, req *PasskeyAssertionRequest) (*UserLoginResponse, error) {
	var issued *IssuedAuthenticationSession
	user, err := s.signIn(ctx, req, func(ctx context.Context, user *domain.User) (err error) {
		issued, err = s.sessions.Issue(ctx, user, domain.SessionAudienceUser)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &UserLoginResponse{
		AccessToken: issued.AccessToken,
		TokenType:   issued.TokenType,
		ExpiresIn:   issued.ExpiresIn,
		User:        user,
	}, nil
}

// NativeSignIn exchanges a passkey for a native access and refresh token pair.
func (s *PasskeyService) NativeSignIn(
	ctx context.Context,
	req *PasskeyAssertionRequest,
) (*NativeSessionResponse, error) {
	var issued *IssuedNativeSession
	user, err := s.signIn(ctx, req, func(ctx context.Context, user *domain.User) (err error) {
		issued, err = s.sessions.IssueNative(ctx, user)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &NativeSessionResponse{
		AccessToken:      issued.AccessToken,
		TokenType:        issued.TokenType,
		ExpiresIn:        issued.ExpiresIn,
		RefreshToken:     issued.RefreshToken,
		RefreshExpiresIn: issued.RefreshExpiresIn,
		User:             user,
	}, nil
}

// signIn proves the passkey and issues the session in one transaction holding the account row, so
// a password reset or an account being disabled either stops the sign-in or ends its session.
//
// An unknown credential, a failed proof, and a disabled or deleted account are the same
// ErrInvalidCredentials. TOTP is not asked for: the passkey itself is possession of the
// authenticator plus the user verification it is required to perform.
func (s *PasskeyService) signIn(
	ctx context.Context,
	req *PasskeyAssertionRequest,
	issue func(context.Context, *domain.User) error,
) (*domain.User, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	now := s.sessions.currentTime()
	var signedIn *domain.User
	var passkeyID uint
	err := func() error {
		session, err := s.consumeChallenge(ctx, req.ChallengeToken, passkeyPurposeSignIn, 0, "", now)
		if err != nil {
			return err
		}
		parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
		if err != nil {
			return rejectPasskey(ctx, "sign_in", err)
		}
		ownerID, err := s.repo.findPasskeyOwner(ctx, parsed.RawID)
		if errors.Is(err, domain.ErrNotFound) {
			return errPasskeyRejected
		}
		if err != nil {
			return err
		}
		return s.repo.withLockedAccount(ctx, ownerID, func(ctx context.Context) error {
			user, err := s.loadPasskeyUser(ctx, ownerID)
			if errors.Is(err, domain.ErrUserNotFound) || errors.Is(err, domain.ErrNotFound) {
				return errPasskeyRejected
			}
			if err != nil {
				return err
			}
			if record := user.find(parsed.RawID); record != nil {
				passkeyID = record.ID
			}
			_, credential, err := s.relyingParty.ValidatePasskeyLogin(
				func([]byte, []byte) (webauthn.User, error) { return user, nil }, *session, parsed,
			)
			if err != nil {
				return rejectPasskey(ctx, "sign_in", err)
			}
			if !user.account.IsActive() {
				return errPasskeyRejected
			}
			if err := s.acceptAssertion(ctx, user, parsed, credential, now); err != nil {
				return err
			}
			if err := issue(ctx, user.account); err != nil {
				return err
			}
			signedIn = user.account
			return nil
		})
	}()
	recordPasskeyChange(ctx, "passkey_sign_in", passkeyID, err)
	if errors.Is(err, errPasskeyRejected) {
		return nil, domain.ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}

	signedIn.LastLogin = &now
	if err := s.repo.RecordLogin(ctx, signedIn.ID, now); err != nil {
		slog.WarnContext(ctx, "user.last_login_update_failed", "user_id", signedIn.ID, "err", err)
	}
	return signedIn, nil
}

// ============================================================================
// Identity confirmation
// ============================================================================

// BeginConfirmation starts proving again who holds a session, with one of the account's passkeys.
func (s *PasskeyService) BeginConfirmation(
	ctx context.Context,
	userID uint,
	sessionID string,
) (*PasskeyAssertionOptionsResponse, error) {
	if err := s.requireEnabled(); err != nil {
		return nil, err
	}
	user, err := s.loadPasskeyUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(user.records) == 0 {
		return nil, domain.ErrNotFound
	}
	options, session, err := s.relyingParty.BeginLogin(user, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, fmt.Errorf("begin passkey confirmation: %w", err)
	}
	challenge, err := s.storeChallenge(ctx, passkeyPurposeConfirm, userID, sessionID, session, s.sessions.currentTime())
	if err != nil {
		return nil, err
	}
	return &PasskeyAssertionOptionsResponse{PasskeyChallenge: *challenge, PublicKey: options.Response}, nil
}

// Confirm marks only the given session as recently authenticated. It stands in for the password
// and the second factor together.
func (s *PasskeyService) Confirm(
	ctx context.Context,
	userID uint,
	sessionID string,
	req *PasskeyAssertionRequest,
) (*ReauthenticationResponse, error) {
	now := time.Time{}
	var passkeyID uint
	err := func() error {
		if err := s.requireEnabled(); err != nil {
			return err
		}
		now = s.sessions.currentTime()
		session, err := s.consumeChallenge(ctx, req.ChallengeToken, passkeyPurposeConfirm, userID, sessionID, now)
		if err != nil {
			return err
		}
		parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
		if err != nil {
			return rejectPasskey(ctx, "confirm", err)
		}
		return s.repo.withLockedAccount(ctx, userID, func(ctx context.Context) error {
			user, err := s.loadPasskeyUser(ctx, userID)
			if err != nil {
				return err
			}
			if record := user.find(parsed.RawID); record != nil {
				passkeyID = record.ID
			}
			credential, err := s.relyingParty.ValidateLogin(user, *session, parsed)
			if err != nil {
				return rejectPasskey(ctx, "confirm", err)
			}
			if err := s.acceptAssertion(ctx, user, parsed, credential, now); err != nil {
				return err
			}
			return s.repo.confirmSession(ctx, userID, sessionID, now)
		})
	}()
	recordPasskeyChange(ctx, "passkey_confirm", passkeyID, err)
	if errors.Is(err, errPasskeyRejected) {
		return nil, domain.ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	return &ReauthenticationResponse{AuthenticatedAt: now, ValidUntil: now.Add(recentAuthenticationWindow)}, nil
}

// ============================================================================
// Shared steps
// ============================================================================

// errPasskeyCloneSuspected marks a rejection caused by the signature counter, for the audit trail.
var errPasskeyCloneSuspected = fmt.Errorf("signature counter did not advance: %w", errPasskeyRejected)

// acceptAssertion applies the policy WebAuthn leaves to the relying party once the signature is
// proven, and records the use.
//
// A counter that does not advance while either side is non-zero means two copies of the key may
// exist, so the assertion is refused and the stored counter stays. Synced passkeys always report
// zero and never reach that case. The passkey is kept: its owner sees it in the list and can
// delete it, and an authenticator that is not cloned works again with its next, higher count.
func (s *PasskeyService) acceptAssertion(
	ctx context.Context,
	user *passkeyUser,
	parsed *protocol.ParsedCredentialAssertionData,
	credential *webauthn.Credential,
	now time.Time,
) error {
	record := user.find(credential.ID)
	if record == nil || !parsed.Response.AuthenticatorData.Flags.HasUserVerified() {
		return errPasskeyRejected
	}
	if credential.Authenticator.CloneWarning {
		slog.WarnContext(ctx, "user.passkey_clone_suspected", "user_id", user.account.ID, "passkey_id", record.ID)
		return errPasskeyCloneSuspected
	}
	return s.repo.recordPasskeyUse(
		ctx, record.ID, int64(credential.Authenticator.SignCount), credential.Flags.BackupState, now,
	)
}

func (s *PasskeyService) loadPasskeyUser(ctx context.Context, userID uint) (*passkeyUser, error) {
	account, err := s.repo.FindByID(ctx, userID)
	if err != nil {
		return nil, currentUserLookupError(err)
	}
	records, err := s.repo.listPasskeys(ctx, userID, config.MaxAuthenticationPasskeysPerUser)
	if err != nil {
		return nil, err
	}
	handle, err := s.repo.findPasskeyUserHandle(ctx, userID)
	if err != nil && (!errors.Is(err, domain.ErrNotFound) || len(records) > 0) {
		return nil, err
	}
	return &passkeyUser{handle: handle, account: account, records: records}, nil
}

func (s *PasskeyService) storeChallenge(
	ctx context.Context,
	purpose passkeyPurpose,
	userID uint,
	sessionID string,
	session *webauthn.SessionData,
	now time.Time,
) (*PasskeyChallenge, error) {
	data, err := json.Marshal(session)
	if err != nil {
		return nil, fmt.Errorf("encode passkey challenge: %w", err)
	}
	id, err := s.sessions.randomBytes(authenticationSessionIDBytes)
	if err != nil {
		return nil, fmt.Errorf("generate passkey challenge ID: %w", err)
	}
	secret, err := s.sessions.randomBytes(authenticationCredentialBytes)
	if err != nil {
		return nil, fmt.Errorf("generate passkey challenge token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	record := &PasskeyChallengePO{
		ID:          base64.RawURLEncoding.EncodeToString(id),
		TokenHash:   hashPasskeyChallengeToken(token),
		Purpose:     string(purpose),
		SessionData: string(data),
		ExpiresAt:   now.Add(s.challengeTTL),
		CreatedAt:   now,
	}
	if purpose != passkeyPurposeSignIn {
		record.UserID, record.SessionID = &userID, &sessionID
	}
	if err := s.repo.createPasskeyChallenge(ctx, record); err != nil {
		return nil, err
	}
	return &PasskeyChallenge{ChallengeToken: token, ExpiresIn: int64(s.challengeTTL / time.Second)}, nil
}

func (s *PasskeyService) consumeChallenge(
	ctx context.Context,
	token string,
	purpose passkeyPurpose,
	userID uint,
	sessionID string,
	now time.Time,
) (*webauthn.SessionData, error) {
	if !validAuthenticationCredential(token) {
		return nil, domain.ErrPasskeyChallengeInvalid
	}
	record, err := s.repo.consumePasskeyChallenge(ctx, hashPasskeyChallengeToken(token), purpose, userID, sessionID, now)
	if err != nil {
		return nil, err
	}
	var session webauthn.SessionData
	if err := json.Unmarshal([]byte(record.SessionData), &session); err != nil {
		return nil, fmt.Errorf("decode passkey challenge: %w", err)
	}
	return &session, nil
}

// rejectPasskey keeps the library's reason for operators and out of the response. The reason
// describes the failed check and carries no key or token.
func rejectPasskey(ctx context.Context, operation string, err error) error {
	attributes := []any{"operation", operation, "reason", err.Error()}
	var detail *protocol.Error
	if errors.As(err, &detail) && detail.DevInfo != "" {
		attributes = append(attributes, "detail", detail.DevInfo)
	}
	slog.InfoContext(ctx, "user.passkey_rejected", attributes...)
	return errPasskeyRejected
}

func recordPasskeyChange(ctx context.Context, operation string, passkeyID uint, err error) {
	change := auditstarter.Change{
		TargetType: "passkey",
		Result:     domain.AuditResultSuccess,
		Metadata:   map[string]any{"operation": operation},
	}
	if passkeyID != 0 {
		change.TargetID = strconv.FormatUint(uint64(passkeyID), 10)
	}
	if err != nil {
		change.Result = domain.AuditResultFailure
	}
	if errors.Is(err, errPasskeyCloneSuspected) {
		change.Metadata["reason"] = "clone_suspected"
	}
	auditstarter.RecordChange(ctx, change)
}

func newPasskeyRecord(userID uint, name string, credential *webauthn.Credential, now time.Time) *PasskeyCredentialPO {
	transports := make([]string, 0, len(credential.Transport))
	for _, transport := range credential.Transport {
		value := string(transport)
		if slices.Contains(knownPasskeyTransports, value) && !slices.Contains(transports, value) {
			transports = append(transports, value)
		}
	}
	aaguid := ""
	if parsed, err := uuid.FromBytes(credential.Authenticator.AAGUID); err == nil {
		aaguid = parsed.String()
	}
	return &PasskeyCredentialPO{
		UserID:         userID,
		CredentialID:   credential.ID,
		PublicKey:      credential.PublicKey,
		SignCount:      int64(credential.Authenticator.SignCount),
		Transports:     strings.Join(transports, ","),
		AAGUID:         aaguid,
		BackupEligible: credential.Flags.BackupEligible,
		BackupState:    credential.Flags.BackupState,
		Name:           name,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func passkeyTransports(value string) []protocol.AuthenticatorTransport {
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	transports := make([]protocol.AuthenticatorTransport, len(parts))
	for index, part := range parts {
		transports[index] = protocol.AuthenticatorTransport(part)
	}
	return transports
}

func passkeyRecordID(record *PasskeyCredentialPO) uint {
	if record == nil {
		return 0
	}
	return record.ID
}

// cleanPasskeyName drops control and formatting characters and bounds the length.
func cleanPasskeyName(value string) string {
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, value))
	if runes := []rune(value); len(runes) > maxPasskeyNameLength {
		value = strings.TrimSpace(string(runes[:maxPasskeyNameLength]))
	}
	return value
}
