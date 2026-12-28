package domain

import (
	"errors"
	"time"
)

// Domain-specific errors
// These are business errors that can be returned by any layer
var (
	// User errors
	ErrUserNotFound              = errors.New("user not found")
	ErrEmailAlreadyExists        = errors.New("email already registered")
	ErrUsernameAlreadyExists     = errors.New("username already registered")
	ErrInvalidCredentials        = errors.New("invalid username or password")
	ErrAccountDisabled           = errors.New("account is disabled")
	ErrAuthenticationRequired    = errors.New("authentication is required")
	ErrPasswordResetTokenInvalid = errors.New("password reset token is invalid")
	ErrPasswordResetTokenExpired = errors.New("password reset token is expired")
	ErrSignInThrottled           = errors.New("too many failed sign-in attempts")
	ErrMFARequired               = errors.New("MFA verification code is required")
	ErrReauthenticationRequired  = errors.New("a recent sign-in is required for this action")
	ErrMFAInvalidCode            = errors.New("invalid MFA verification code")
	ErrMFAChallengeInvalid       = errors.New("MFA challenge is invalid or expired")
	ErrMFAAlreadyEnabled         = errors.New("MFA is already enabled")
	ErrMFANotEnabled             = errors.New("MFA is not enabled")
	ErrPasskeysDisabled          = errors.New("passkeys are not enabled")
	ErrPasskeyChallengeInvalid   = errors.New("passkey challenge is invalid or expired")
	ErrPasskeyVerificationFailed = errors.New("passkey could not be verified")
	ErrPasskeyAlreadyRegistered  = errors.New("passkey is already registered")
	ErrPasskeyLimitReached       = errors.New("passkey limit reached")
	ErrSSOProviderNotFound       = errors.New("SSO provider not found")
	ErrSSOStateInvalid           = errors.New("SSO state is invalid or expired")
	ErrSSOExchangeFailed         = errors.New("SSO identity verification failed")
	ErrSSOLinkRequired           = errors.New("this identity cannot sign in until an account connects it")
	ErrSSOEmailRequired          = errors.New("the identity provider shared no usable email address")
	ErrIdentityAlreadyLinked     = errors.New("identity is connected to another account")
	ErrIdentityProviderConnected = errors.New("another identity of this provider is already connected")
	ErrLastSignInMethod          = errors.New("the account would have no way left to sign in")

	// Permission errors
	ErrPermissionDenied            = errors.New("permission denied")
	ErrPermissionUnknown           = errors.New("permission is not registered")
	ErrAccessRoleNotFound          = errors.New("access role not found")
	ErrAccessRoleSlugAlreadyExists = errors.New("access role slug already exists")

	// API key errors
	ErrAPIKeyNotFound = errors.New("api key not found")
	ErrAPIKeyInvalid  = errors.New("api key is invalid")
	ErrAPIKeyExpired  = errors.New("api key is expired")
	ErrAPIKeyRevoked  = errors.New("api key is revoked")

	// Organization errors
	ErrOrganizationNotFound                       = errors.New("organization not found")
	ErrOrganizationContextRequired                = errors.New("organization context is required")
	ErrOrganizationContextInvalid                 = errors.New("organization context is invalid")
	ErrOrganizationSlugAlreadyExists              = errors.New("organization slug already exists")
	ErrOrganizationOwnershipTransferRequired      = errors.New("organization ownership must be transferred first")
	ErrOrganizationOwnershipTransferTargetInvalid = errors.New("organization ownership transfer target is invalid")
	ErrOrganizationMembershipExitRequired         = errors.New("organization memberships must be exited before account deletion")
	ErrOrganizationMemberNotFound                 = errors.New("organization member not found")
	ErrOrganizationInvitationNotFound             = errors.New("organization invitation not found")
	ErrOrganizationInvitationInvalid              = errors.New("organization invitation is invalid")
	ErrOrganizationInvitationExpired              = errors.New("organization invitation is expired")
	ErrOrganizationInvitationEmailMismatch        = errors.New("organization invitation belongs to another account")
	ErrOrganizationInvitationAlreadyPending       = errors.New("organization invitation is already pending")
	ErrOrganizationMemberAlreadyExists            = errors.New("organization member already exists")

	// Notification errors
	ErrNotificationNotFound            = errors.New("notification not found")
	ErrNotificationIdempotencyConflict = errors.New("notification idempotency key conflicts with existing content")
	ErrNotificationInvalidChannel      = errors.New("notification channel is invalid")
	ErrNotificationStreamLimit         = errors.New("user has too many open notification streams")
	ErrNotificationStreamCapacity      = errors.New("process has too many open notification streams")

	// Asset errors
	ErrAssetNotFound            = errors.New("asset not found")
	ErrAssetNotReady            = errors.New("asset is not ready")
	ErrAssetIdempotencyConflict = errors.New("asset idempotency key conflicts with existing metadata")
	ErrAssetCleanupRequired     = errors.New("active assets must be deleted before account deletion")
	ErrAssetUploadExpired       = errors.New("asset upload expired")
	ErrAssetSizeExceeded        = errors.New("asset size exceeds policy")
	ErrAssetInvalidMediaType    = errors.New("asset media type is invalid")

	// Setting errors
	ErrSettingNotFound             = errors.New("setting not found")
	ErrSettingInvalidValue         = errors.New("setting value is invalid")
	ErrSettingVersionConflict      = errors.New("setting version conflict")
	ErrSettingPreconditionRequired = errors.New("setting version precondition is required")

	// Feature flag errors
	ErrFeatureFlagNotFound                 = errors.New("feature flag not found")
	ErrFeatureOverrideNotFound             = errors.New("feature flag override not found")
	ErrFeatureOverrideVersionConflict      = errors.New("feature flag override version conflict")
	ErrFeatureOverridePreconditionRequired = errors.New("feature flag override version precondition is required")

	// Usage errors
	ErrUsageMetricNotFound       = errors.New("usage metric not found")
	ErrUsageInvalidEvent         = errors.New("usage event is invalid")
	ErrUsageEventOutsideWindow   = errors.New("usage event is outside the accepted time window")
	ErrUsageIdempotencyConflict  = errors.New("usage event idempotency conflict")
	ErrUsageQuotaExceeded        = errors.New("usage quota exceeded")
	ErrUsageQuotaVersionConflict = errors.New("usage quota version conflict")
	ErrUsagePreconditionRequired = errors.New("usage quota version precondition is required")

	// Webhook errors
	ErrWebhookEndpointNotFound        = errors.New("webhook endpoint not found")
	ErrWebhookDeliveryNotFound        = errors.New("webhook delivery not found")
	ErrWebhookInvalidEventType        = errors.New("webhook event type is invalid")
	ErrWebhookInvalidTarget           = errors.New("webhook target is invalid")
	ErrWebhookIdempotencyConflict     = errors.New("webhook event idempotency conflict")
	ErrWebhookEndpointVersionConflict = errors.New("webhook endpoint version conflict")
	ErrWebhookPreconditionRequired    = errors.New("webhook endpoint version precondition is required")
	ErrWebhookReplayNotAllowed        = errors.New("webhook delivery replay is not allowed")

	// Generic errors
	ErrNotFound           = errors.New("resource not found")
	ErrConflict           = errors.New("resource already exists")
	ErrInvalidInput       = errors.New("invalid input")
	ErrServiceUnavailable = errors.New("required service unavailable")

	ErrOperatorForbidden       = errors.New("caller is not a platform operator")
	ErrOperatorTargetProtected = errors.New("target account holds an operator grant")
)

// Events
const (
	EventUserCreated = "user.created"
)

// UserCreatedEvent is triggered when a new user registers
type UserCreatedEvent struct {
	User       *User
	occurredAt time.Time
}

func NewUserCreatedEvent(user *User) UserCreatedEvent {
	return UserCreatedEvent{
		User:       user,
		occurredAt: time.Now(),
	}
}

func (e UserCreatedEvent) EventName() string {
	return EventUserCreated
}

func (e UserCreatedEvent) OccurredAt() time.Time {
	return e.occurredAt
}

func (e UserCreatedEvent) Data() any {
	return e.User
}
