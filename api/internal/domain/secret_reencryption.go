package domain

import "context"

// SecretReencryptionRequest asks for one bounded batch of stored ciphertexts to be moved to the
// current encryption key.
type SecretReencryptionRequest struct {
	// AfterID resumes the scan after this row identifier; zero starts from the beginning.
	AfterID uint64
	// Batch is the maximum number of rows to examine.
	Batch int
	// DryRun counts what would be re-encrypted without writing.
	DryRun bool
}

// SecretReencryptionResult reports one batch. Only secrets not yet on the current key are examined.
type SecretReencryptionResult struct {
	// Examined is the number of stored secrets read that were not on the current key.
	Examined int
	// Reencrypted is the number of secrets moved to the current key (or that a dry run would move).
	Reencrypted int
	// Failed is the number of secrets no configured key can decrypt. They are left untouched.
	Failed int
	// Conflicts is the number of secrets a concurrent writer changed first. They are left untouched.
	Conflicts int
	// NextAfterID is the cursor for the next batch.
	NextAfterID uint64
	// Done reports that the scan reached the end of the table.
	Done bool
}

// MFASecretReencrypter moves stored MFA secrets to the current MFA encryption key.
type MFASecretReencrypter interface {
	ReencryptMFASecrets(context.Context, SecretReencryptionRequest) (*SecretReencryptionResult, error)
}

// WebhookSecretReencrypter moves stored webhook signing secrets to the current webhook
// encryption key.
type WebhookSecretReencrypter interface {
	ReencryptWebhookSecrets(context.Context, SecretReencryptionRequest) (*SecretReencryptionResult, error)
}
