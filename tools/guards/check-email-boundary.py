#!/usr/bin/env python3

"""Keep outbound email configuration, safety limits, callers, and guidance aligned."""

from __future__ import annotations

import re
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]


def read(relative_path: str) -> str:
    # A directory stands for a Go package: its non-test files read as one text, so a check
    # holds wherever in the package a declaration lives.
    package_dir = ROOT / relative_path
    if package_dir.is_dir():
        return "\n".join(
            source.read_text(encoding="utf-8")
            for source in sorted(package_dir.glob("*.go"))
            if not source.name.endswith("_test.go")
        )
    path = ROOT / relative_path
    if not path.exists():
        raise FileNotFoundError(relative_path)
    return path.read_text(encoding="utf-8")


def require_all(
    failures: list[str], relative_path: str, markers: tuple[str, ...]
) -> None:
    try:
        content = read(relative_path)
    except FileNotFoundError:
        failures.append(f"{relative_path} is missing")
        return
    for marker in markers:
        if marker not in content:
            failures.append(f"{relative_path} must contain {marker!r}")


def main() -> int:
    failures: list[str] = []

    require_all(
        failures,
        "api/internal/infra/config",
        (
            "DefaultEmailRequestTimeout = 10 * time.Second",
            "RequestTimeout time.Duration",
            'env.GetDuration("MAIL_REQUEST_TIMEOUT", DefaultEmailRequestTimeout)',
            "validateEmailConfig(cfg.Email, isProd, cfg.Queue.Driver)",
            "MAIL_FROM and RESEND_API_KEY must be configured together",
            "MAIL_QUEUE_ENCRYPTION_KEY is required in production",
            "writes message bodies to the log and cannot be used in production",
        ),
    )
    require_all(
        failures,
        "api/internal/capabilities/mail",
        (
            "context.WithTimeout(ctx, t.timeout)",
            "context.WithTimeout(ctx, t.cfg.Timeout)",
            "http.NewRequestWithContext(",
            "io.LimitReader(response.Body, maxProviderResponseBytes+1)",
            "MaxRecipients = 50",
            "maxProviderResponseBytes = 64 * 1024",
            "ErrNotConfigured",
            "ProviderError",
            'htmltemplate "html/template"',
            "ErrSMTPSecurityUnavailable",
            'request.Header.Set("Idempotency-Key", message.IdempotencyKey)',
        ),
    )
    require_all(
        failures,
        "api/internal/infra/email",
        (
            "cfg.Email.QueueEncryptionKey",
            "envelopeSealed",
            "queue.RegisterJobFactory(&MailDeliveryJob{}",
        ),
    )
    require_all(
        failures,
        "api/internal/modules/user/service.go",
        (
            "IsConfigured() bool",
            "SendPasswordResetEmail(ctx context.Context",
            "context.WithoutCancel(ctx)",
            "user.password_reset_lookup_failed",
            '"error_type", fmt.Sprintf("%T", err)',
            "s.mailer.SendPasswordResetEmail(ctx",
        ),
    )
    require_all(
        failures,
        "api/internal/modules/user/listener.go",
        (
            "user.welcome_email_delivery_failed",
            '"user_id", user.ID',
            "h.mailer.SendWelcomeEmail(ctx",
        ),
    )
    require_all(
        failures,
        "api/docs/MAIL.md",
        (
            "optional outbound mail capability",
            "not a notification starter",
            "reads at most 64 KiB",
            "MAIL_QUEUE_ENCRYPTION_KEY",
            "notification starter keeps its own delivery ledger",
            "persist their business state before sending mail",
        ),
    )
    require_all(
        failures,
        "api/.env.example",
        (
            "MAIL_DRIVER=",
            "MAIL_FROM=",
            "MAIL_QUEUE_ENCRYPTION_KEY=",
            "MAIL_REQUEST_TIMEOUT=10s",
            "RESEND_API_KEY=",
            "SMTP_ENCRYPTION=starttls",
        ),
    )

    # The log transport is the one deliberate exception to "never log a message": it exists to
    # show mail in development, and configuration rejects it in production.
    email_sources: dict[str, str] = {}
    for package in ("api/internal/infra/email", "api/internal/capabilities/mail"):
        for source in sorted((ROOT / package).glob("*.go")):
            if source.name.endswith("_test.go") or source.name == "log.go":
                continue
            email_sources[f"{package}/{source.name}"] = source.read_text(encoding="utf-8")
    forbidden = (
        (r"\bdefaultService\b", "process-global email service"),
        (r"(?m)^func SendEmail\(", "package-global SendEmail function"),
        (r"http\.NewRequest\(", "request without caller context"),
        (r"io\.ReadAll\(response\.Body\)", "unbounded provider body read"),
        (r'"to"\s*[:,]\s*(?:to|message\.To)\b', "raw recipient logging"),
        (r'"subject"\s*[:,]\s*(?:subject|message\.Subject)\b', "subject logging"),
        (r"string\(body\)", "provider response body exposure"),
    )
    for relative_path, email_source in email_sources.items():
        for pattern, description in forbidden:
            if re.search(pattern, email_source):
                failures.append(f"{relative_path} contains forbidden {description}")

    if failures:
        print("Email boundary check failed:", file=sys.stderr)
        for failure in failures:
            print(f"  {failure}", file=sys.stderr)
        return 1

    print(
        "Email boundary check passed "
        "(50-recipient cap, 10s timeout, 64 KiB response cap, no provider-body exposure, sealed queue)."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
