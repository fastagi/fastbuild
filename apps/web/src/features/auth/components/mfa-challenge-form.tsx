'use client';

import { useState } from 'react';
import { AlertCircle, ArrowLeft, ShieldCheck } from 'lucide-react';

import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { useVerifyMfaChallenge } from '@/features/auth/hooks/use-auth';
import type { MfaChallengeResponse } from '@/features/auth/types';
import { resolveAuthErrorKey } from '@/features/auth/utils/auth-error';
import { useT } from '@/i18n';

interface MfaChallengeFormProps {
  challenge: MfaChallengeResponse;
  returnUrl?: string | null;
  onCancel: () => void;
}

/** Second step of any sign-in whose account has two-factor verification on. */
export function MfaChallengeForm({ challenge, returnUrl, onCancel }: MfaChallengeFormProps) {
  const t = useT();
  const verifyMfa = useVerifyMfaChallenge(returnUrl);
  const [code, setCode] = useState('');
  const [codeError, setCodeError] = useState<string | undefined>(undefined);

  const handleSubmit = (event: React.FormEvent) => {
    event.preventDefault();
    const trimmed = code.trim();
    if (!trimmed) {
      setCodeError(t.auth('mfaCodeRequired'));
      document.getElementById('mfa-code')?.focus();
      return;
    }

    setCodeError(undefined);
    verifyMfa.mutate({ challenge_token: challenge.challenge_token, code: trimmed });
  };

  return (
    <Card className="border-none shadow-none bg-transparent">
      <CardHeader className="space-y-1 px-0">
        <div className="flex items-center gap-2">
          <ShieldCheck aria-hidden="true" className="size-5 text-primary" />
          <CardTitle className="text-2xl font-bold tracking-tight">{t.auth('mfaTitle')}</CardTitle>
        </div>
        <CardDescription>{t.auth('mfaDescription')}</CardDescription>
      </CardHeader>
      <CardContent className="px-0 pt-4">
        <form
          onSubmit={handleSubmit}
          className="space-y-4"
          aria-busy={verifyMfa.isPending}
          noValidate
        >
          {verifyMfa.error && (
            <Alert variant="destructive">
              <AlertCircle aria-hidden="true" className="size-4" />
              <AlertDescription>{t(resolveAuthErrorKey(verifyMfa.error, 'mfa'))}</AlertDescription>
            </Alert>
          )}

          <div className="space-y-2">
            <Label htmlFor="mfa-code">{t.auth('mfaCodeLabel')}</Label>
            <Input
              id="mfa-code"
              name="code"
              type="text"
              inputMode="numeric"
              autoComplete="one-time-code"
              placeholder={t.auth('mfaCodePlaceholder')}
              required
              disabled={verifyMfa.isPending}
              root
              className="bg-bg-canvas font-mono tracking-wider"
              value={code}
              errorText={codeError}
              onChange={event => {
                setCode(event.target.value);
                setCodeError(undefined);
                if (verifyMfa.error) {
                  verifyMfa.reset();
                }
              }}
            />
          </div>

          <Button type="submit" className="w-full font-semibold" loading={verifyMfa.isPending}>
            {t.auth('mfaVerifySubmit')}
          </Button>

          <Button
            type="button"
            variant="ghost"
            className="w-full"
            disabled={verifyMfa.isPending}
            onClick={onCancel}
          >
            <ArrowLeft aria-hidden="true" className="size-4" />
            {t.auth('backToSignIn')}
          </Button>
        </form>
      </CardContent>
    </Card>
  );
}
