package domain

// Stable machine-readable error codes used by the API layer.
//
// Naming rules:
// - UPPERCASE segments separated by dots
// - first segment = scope/domain
// - remaining segment(s) = specific reason
//
// Examples:
// - USER.NOT_FOUND
// - AUTH.INVALID_CREDENTIALS
// - API_KEY.REVOKED
const (
	CodeInternal           = "COMMON.INTERNAL"
	CodeNotFound           = "COMMON.NOT_FOUND"
	CodeConflict           = "COMMON.CONFLICT"
	CodeInvalidInput       = "COMMON.INVALID_INPUT"
	CodeValidationFailed   = "COMMON.VALIDATION_FAILED"
	CodeRateLimited        = "COMMON.RATE_LIMITED"
	CodeRequestTooLarge    = "COMMON.REQUEST_TOO_LARGE"
	CodeTimeout            = "COMMON.TIMEOUT"
	CodeServiceUnavailable = "COMMON.SERVICE_UNAVAILABLE"

	CodeUserNotFound              = "USER.NOT_FOUND"
	CodeEmailAlreadyExists        = "USER.EMAIL_ALREADY_EXISTS"
	CodeUsernameAlreadyExists     = "USER.USERNAME_ALREADY_EXISTS"
	CodeInvalidCredentials        = "AUTH.INVALID_CREDENTIALS"
	CodeAccountDisabled           = "AUTH.ACCOUNT_DISABLED"
	CodePasswordResetTokenInvalid = "AUTH.PASSWORD_RESET_TOKEN_INVALID"
	CodePasswordResetTokenExpired = "AUTH.PASSWORD_RESET_TOKEN_EXPIRED"
	CodeMFARequired               = "AUTH.MFA_REQUIRED"
	CodeReauthenticationRequired  = "AUTH.REAUTHENTICATION_REQUIRED"
	CodeMFAInvalidCode            = "AUTH.MFA_INVALID_CODE"
	CodeMFAChallengeInvalid       = "AUTH.MFA_CHALLENGE_INVALID"
	CodeMFAAlreadyEnabled         = "AUTH.MFA_ALREADY_ENABLED"
	CodeMFANotEnabled             = "AUTH.MFA_NOT_ENABLED"
	CodePasskeysDisabled          = "AUTH.PASSKEYS_DISABLED"
	CodePasskeyChallengeInvalid   = "AUTH.PASSKEY_CHALLENGE_INVALID"
	CodePasskeyVerificationFailed = "AUTH.PASSKEY_VERIFICATION_FAILED"
	CodePasskeyAlreadyRegistered  = "AUTH.PASSKEY_ALREADY_REGISTERED"
	CodePasskeyLimitReached       = "AUTH.PASSKEY_LIMIT_REACHED"
	CodeSSOProviderNotFound       = "AUTH.SSO_PROVIDER_NOT_FOUND"
	CodeSSOStateInvalid           = "AUTH.SSO_STATE_INVALID"
	CodeSSOExchangeFailed         = "AUTH.SSO_EXCHANGE_FAILED"
	CodeSSOLinkRequired           = "AUTH.SSO_LINK_REQUIRED"
	CodeSSOEmailRequired          = "AUTH.SSO_EMAIL_REQUIRED"
	CodeIdentityAlreadyLinked     = "AUTH.IDENTITY_ALREADY_LINKED"
	CodeIdentityProviderConnected = "AUTH.IDENTITY_PROVIDER_CONNECTED"
	CodeLastSignInMethod          = "AUTH.LAST_SIGN_IN_METHOD"

	CodePermissionDenied            = "PERMISSION.DENIED"
	CodePermissionUnknown           = "PERMISSION.UNKNOWN"
	CodeAccessRoleNotFound          = "PERMISSION.ROLE_NOT_FOUND"
	CodeAccessRoleSlugAlreadyExists = "PERMISSION.ROLE_SLUG_ALREADY_EXISTS"

	CodeAPIKeyNotFound = "API_KEY.NOT_FOUND"
	CodeAPIKeyInvalid  = "API_KEY.INVALID"
	CodeAPIKeyExpired  = "API_KEY.EXPIRED"
	CodeAPIKeyRevoked  = "API_KEY.REVOKED"

	CodeOrganizationNotFound                       = "ORGANIZATION.NOT_FOUND"
	CodeOrganizationContextRequired                = "ORGANIZATION.CONTEXT_REQUIRED"
	CodeOrganizationContextInvalid                 = "ORGANIZATION.CONTEXT_INVALID"
	CodeOrganizationSlugAlreadyExists              = "ORGANIZATION.SLUG_ALREADY_EXISTS"
	CodeOrganizationOwnershipTransferRequired      = "ORGANIZATION.OWNERSHIP_TRANSFER_REQUIRED"
	CodeOrganizationOwnershipTransferTargetInvalid = "ORGANIZATION.OWNERSHIP_TRANSFER_TARGET_INVALID"
	CodeOrganizationMembershipExitRequired         = "ORGANIZATION.MEMBERSHIP_EXIT_REQUIRED"
	CodeOrganizationMemberNotFound                 = "ORGANIZATION.MEMBER_NOT_FOUND"
	CodeOrganizationInvitationNotFound             = "ORGANIZATION.INVITATION.NOT_FOUND"
	CodeOrganizationInvitationInvalid              = "ORGANIZATION.INVITATION.INVALID"
	CodeOrganizationInvitationExpired              = "ORGANIZATION.INVITATION.EXPIRED"
	CodeOrganizationInvitationEmailMismatch        = "ORGANIZATION.INVITATION.EMAIL_MISMATCH"
	CodeOrganizationInvitationAlreadyPending       = "ORGANIZATION.INVITATION.ALREADY_PENDING"
	CodeOrganizationMemberAlreadyExists            = "ORGANIZATION.MEMBER_ALREADY_EXISTS"

	CodeNotificationNotFound            = "NOTIFICATION.NOT_FOUND"
	CodeNotificationIdempotencyConflict = "NOTIFICATION.IDEMPOTENCY_CONFLICT"
	CodeNotificationInvalidChannel      = "NOTIFICATION.INVALID_CHANNEL"
	CodeNotificationStreamLimit         = "NOTIFICATION.STREAM_LIMIT_REACHED"
	CodeNotificationStreamCapacity      = "NOTIFICATION.STREAM_CAPACITY_REACHED"

	CodeAssetNotFound            = "ASSET.NOT_FOUND"
	CodeAssetNotReady            = "ASSET.NOT_READY"
	CodeAssetIdempotencyConflict = "ASSET.IDEMPOTENCY_CONFLICT"
	CodeAssetCleanupRequired     = "ASSET.CLEANUP_REQUIRED"
	CodeAssetUploadExpired       = "ASSET.UPLOAD_EXPIRED"
	CodeAssetSizeExceeded        = "ASSET.SIZE_EXCEEDED"
	CodeAssetInvalidMediaType    = "ASSET.INVALID_MEDIA_TYPE"

	CodeSettingNotFound             = "SETTING.NOT_FOUND"
	CodeSettingInvalidValue         = "SETTING.INVALID_VALUE"
	CodeSettingVersionConflict      = "SETTING.VERSION_CONFLICT"
	CodeSettingPreconditionRequired = "SETTING.PRECONDITION_REQUIRED"

	CodeFeatureFlagNotFound                 = "FEATURE.FLAG_NOT_FOUND"
	CodeFeatureOverrideNotFound             = "FEATURE.OVERRIDE_NOT_FOUND"
	CodeFeatureOverrideVersionConflict      = "FEATURE.OVERRIDE_VERSION_CONFLICT"
	CodeFeatureOverridePreconditionRequired = "FEATURE.PRECONDITION_REQUIRED"

	CodeUsageMetricNotFound       = "USAGE.METRIC_NOT_FOUND"
	CodeUsageInvalidEvent         = "USAGE.INVALID_EVENT"
	CodeUsageEventOutsideWindow   = "USAGE.EVENT_OUTSIDE_WINDOW"
	CodeUsageIdempotencyConflict  = "USAGE.IDEMPOTENCY_CONFLICT"
	CodeUsageQuotaExceeded        = "USAGE.QUOTA_EXCEEDED"
	CodeUsageQuotaVersionConflict = "USAGE.QUOTA_VERSION_CONFLICT"
	CodeUsagePreconditionRequired = "USAGE.PRECONDITION_REQUIRED"

	CodeWebhookEndpointNotFound        = "WEBHOOK.ENDPOINT_NOT_FOUND"
	CodeWebhookDeliveryNotFound        = "WEBHOOK.DELIVERY_NOT_FOUND"
	CodeWebhookInvalidEventType        = "WEBHOOK.INVALID_EVENT_TYPE"
	CodeWebhookInvalidTarget           = "WEBHOOK.INVALID_TARGET"
	CodeWebhookIdempotencyConflict     = "WEBHOOK.IDEMPOTENCY_CONFLICT"
	CodeWebhookEndpointVersionConflict = "WEBHOOK.ENDPOINT_VERSION_CONFLICT"
	CodeWebhookPreconditionRequired    = "WEBHOOK.PRECONDITION_REQUIRED"
	CodeWebhookReplayNotAllowed        = "WEBHOOK.REPLAY_NOT_ALLOWED"

	CodeOperatorForbidden       = "OPERATOR.FORBIDDEN"
	CodeOperatorOriginRejected  = "OPERATOR.ORIGIN_REJECTED"
	CodeOperatorCSRFRejected    = "OPERATOR.CSRF_REJECTED"
	CodeOperatorTargetProtected = "OPERATOR.TARGET_PROTECTED"
)

// ErrorCodes returns every code declared above. Startup validation uses it to reject an error
// mapping that points at an undeclared code and to detect two constants sharing one value. A test
// keeps the list in step with the constants.
func ErrorCodes() []string {
	return []string{
		CodeInternal,
		CodeNotFound,
		CodeConflict,
		CodeInvalidInput,
		CodeValidationFailed,
		CodeRateLimited,
		CodeRequestTooLarge,
		CodeTimeout,
		CodeServiceUnavailable,
		CodeUserNotFound,
		CodeEmailAlreadyExists,
		CodeUsernameAlreadyExists,
		CodeInvalidCredentials,
		CodeAccountDisabled,
		CodePasswordResetTokenInvalid,
		CodePasswordResetTokenExpired,
		CodeMFARequired,
		CodeReauthenticationRequired,
		CodeMFAInvalidCode,
		CodeMFAChallengeInvalid,
		CodeMFAAlreadyEnabled,
		CodeMFANotEnabled,
		CodePasskeysDisabled,
		CodePasskeyChallengeInvalid,
		CodePasskeyVerificationFailed,
		CodePasskeyAlreadyRegistered,
		CodePasskeyLimitReached,
		CodeSSOProviderNotFound,
		CodeSSOStateInvalid,
		CodeSSOExchangeFailed,
		CodeSSOLinkRequired,
		CodeSSOEmailRequired,
		CodeIdentityAlreadyLinked,
		CodeIdentityProviderConnected,
		CodeLastSignInMethod,
		CodePermissionDenied,
		CodePermissionUnknown,
		CodeAccessRoleNotFound,
		CodeAccessRoleSlugAlreadyExists,
		CodeAPIKeyNotFound,
		CodeAPIKeyInvalid,
		CodeAPIKeyExpired,
		CodeAPIKeyRevoked,
		CodeOrganizationNotFound,
		CodeOrganizationContextRequired,
		CodeOrganizationContextInvalid,
		CodeOrganizationSlugAlreadyExists,
		CodeOrganizationOwnershipTransferRequired,
		CodeOrganizationOwnershipTransferTargetInvalid,
		CodeOrganizationMembershipExitRequired,
		CodeOrganizationMemberNotFound,
		CodeOrganizationInvitationNotFound,
		CodeOrganizationInvitationInvalid,
		CodeOrganizationInvitationExpired,
		CodeOrganizationInvitationEmailMismatch,
		CodeOrganizationInvitationAlreadyPending,
		CodeOrganizationMemberAlreadyExists,
		CodeNotificationNotFound,
		CodeNotificationIdempotencyConflict,
		CodeNotificationInvalidChannel,
		CodeNotificationStreamLimit,
		CodeNotificationStreamCapacity,
		CodeAssetNotFound,
		CodeAssetNotReady,
		CodeAssetIdempotencyConflict,
		CodeAssetCleanupRequired,
		CodeAssetUploadExpired,
		CodeAssetSizeExceeded,
		CodeAssetInvalidMediaType,
		CodeSettingNotFound,
		CodeSettingInvalidValue,
		CodeSettingVersionConflict,
		CodeSettingPreconditionRequired,
		CodeFeatureFlagNotFound,
		CodeFeatureOverrideNotFound,
		CodeFeatureOverrideVersionConflict,
		CodeFeatureOverridePreconditionRequired,
		CodeUsageMetricNotFound,
		CodeUsageInvalidEvent,
		CodeUsageEventOutsideWindow,
		CodeUsageIdempotencyConflict,
		CodeUsageQuotaExceeded,
		CodeUsageQuotaVersionConflict,
		CodeUsagePreconditionRequired,
		CodeWebhookEndpointNotFound,
		CodeWebhookDeliveryNotFound,
		CodeWebhookInvalidEventType,
		CodeWebhookInvalidTarget,
		CodeWebhookIdempotencyConflict,
		CodeWebhookEndpointVersionConflict,
		CodeWebhookPreconditionRequired,
		CodeWebhookReplayNotAllowed,
		CodeOperatorForbidden,
		CodeOperatorOriginRejected,
		CodeOperatorCSRFRejected,
		CodeOperatorTargetProtected,
	}
}
