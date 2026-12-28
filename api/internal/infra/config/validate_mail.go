package config

// Startup validation of the outbound mail configuration.

import (
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
)

// minMailQueueKeyLength matches the other at-rest encryption keys.
const minMailQueueKeyLength = 32

var mailLocalePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

func validateEmailConfig(emailConfig EmailConfig, isProduction bool, queueDriver string) error {
	driver := strings.ToLower(strings.TrimSpace(emailConfig.Driver))
	switch driver {
	case "", MailDriverResend, MailDriverSMTP, MailDriverLog:
	default:
		return fmt.Errorf("MAIL_DRIVER must be %s, %s, or %s", MailDriverResend, MailDriverSMTP, MailDriverLog)
	}
	fromConfigured := strings.TrimSpace(emailConfig.From) != ""
	apiKeyConfigured := strings.TrimSpace(emailConfig.ResendAPIKey) != ""
	if (driver == "" || driver == MailDriverResend) && fromConfigured != apiKeyConfigured {
		return fmt.Errorf("MAIL_FROM and RESEND_API_KEY must be configured together")
	}
	if driver == MailDriverResend && !apiKeyConfigured {
		return fmt.Errorf("MAIL_FROM and RESEND_API_KEY must be configured together when MAIL_DRIVER=%s", MailDriverResend)
	}
	if emailConfig.RequestTimeout < 0 {
		return fmt.Errorf("MAIL_REQUEST_TIMEOUT must not be negative")
	}
	if err := validateMailBrand(emailConfig); err != nil {
		return err
	}
	queueKey := strings.TrimSpace(emailConfig.QueueEncryptionKey)
	if queueKey != "" && len(queueKey) < minMailQueueKeyLength {
		return fmt.Errorf("MAIL_QUEUE_ENCRYPTION_KEY must be at least %d characters", minMailQueueKeyLength)
	}

	resolved := emailConfig.ResolvedDriver()
	if resolved == "" {
		return nil
	}
	if emailConfig.RequestTimeout == 0 {
		return fmt.Errorf("MAIL_REQUEST_TIMEOUT must be greater than 0 when email is configured")
	}
	if fromConfigured {
		if _, err := mail.ParseAddress(strings.TrimSpace(emailConfig.From)); err != nil {
			return fmt.Errorf("MAIL_FROM must be a valid email address: %w", err)
		}
	}
	switch resolved {
	case MailDriverSMTP:
		if !fromConfigured {
			return fmt.Errorf("MAIL_FROM is required when MAIL_DRIVER=%s", MailDriverSMTP)
		}
		if err := validateSMTPConfig(emailConfig.SMTP, isProduction); err != nil {
			return err
		}
	case MailDriverLog:
		if isProduction {
			return fmt.Errorf("MAIL_DRIVER=%s writes message bodies to the log and cannot be used in production", MailDriverLog)
		}
	}
	// Queued mail carries one-time tokens. A durable queue keeps it in the database, so production
	// must seal it.
	if isProduction && strings.EqualFold(strings.TrimSpace(queueDriver), "postgres") && queueKey == "" {
		return fmt.Errorf("MAIL_QUEUE_ENCRYPTION_KEY is required in production when QUEUE_DRIVER=postgres and email is configured")
	}
	return nil
}

func validateMailBrand(emailConfig EmailConfig) error {
	for _, address := range []struct{ key, value string }{
		{"MAIL_REPLY_TO", emailConfig.ReplyTo},
		{"MAIL_SUPPORT_ADDRESS", emailConfig.SupportAddress},
	} {
		value := strings.TrimSpace(address.value)
		if value == "" {
			continue
		}
		if _, err := mail.ParseAddress(value); err != nil || strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("%s must be a valid email address", address.key)
		}
	}
	if baseURL := strings.TrimSpace(emailConfig.BaseURL); baseURL != "" {
		parsed, err := url.Parse(baseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("MAIL_BASE_URL must be an absolute http or https URL")
		}
	}
	if locale := strings.TrimSpace(emailConfig.DefaultLocale); locale != "" && !mailLocalePattern.MatchString(locale) {
		return fmt.Errorf("MAIL_DEFAULT_LOCALE must be a language tag such as en or zh-Hans")
	}
	return nil
}

func validateSMTPConfig(smtp SMTPConfig, isProduction bool) error {
	host := strings.TrimSpace(smtp.Host)
	if host == "" || strings.ContainsAny(host, " \t\r\n/:") && net.ParseIP(host) == nil {
		return fmt.Errorf("SMTP_HOST must be a host name or IP address when MAIL_DRIVER=%s", MailDriverSMTP)
	}
	if smtp.Port < 1 || smtp.Port > 65535 {
		return fmt.Errorf("SMTP_PORT must be between 1 and 65535")
	}
	encryption := strings.ToLower(strings.TrimSpace(smtp.Encryption))
	switch encryption {
	case SMTPEncryptionSTARTTLS, SMTPEncryptionTLS:
	case SMTPEncryptionNone:
		if isProduction {
			return fmt.Errorf("SMTP_ENCRYPTION=%s cannot be used in production", SMTPEncryptionNone)
		}
	default:
		return fmt.Errorf("SMTP_ENCRYPTION must be %s, %s, or %s", SMTPEncryptionSTARTTLS, SMTPEncryptionTLS, SMTPEncryptionNone)
	}
	usernameConfigured := strings.TrimSpace(smtp.Username) != ""
	if usernameConfigured != (smtp.Password != "") {
		return fmt.Errorf("SMTP_USERNAME and SMTP_PASSWORD must be configured together")
	}
	if usernameConfigured && encryption == SMTPEncryptionNone && !isLoopbackHost(host) {
		return fmt.Errorf("SMTP_USERNAME and SMTP_PASSWORD need SMTP_ENCRYPTION=%s or %s unless SMTP_HOST is local", SMTPEncryptionSTARTTLS, SMTPEncryptionTLS)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
