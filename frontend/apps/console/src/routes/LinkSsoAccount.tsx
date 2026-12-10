// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { isExpired } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { serverErrorCode } from '@/i18n/signInError';
import { SsoLinkUpgradeInProgressError } from '@/lib/api/user-management';
import { startSsoLink } from '@/lib/sso';
import { errMessage } from '@/routes/common';

// Links the signed-in person's own account at an identity provider to their identity, so
// they can sign in through it afterwards. The server decides everything that matters: it
// picks the connection from the identity's own email domain, accepts only a password sign-in,
// and only a provider that reports this identity's own email address. This starts the flow
// and navigates to the address the server returns, exactly as given; the provider then
// returns to the sign-in completion page, which reports how the link went.
//
// The server takes only the identity token of a password sign-in, which lasts 15 minutes. A
// lapsed one cannot be renewed from the tenant session (that token names no sign-in), so
// this says to sign in again and offers the way, rather than the action disappearing.
//
// An account whose password was set by accepting an invitation must give the password again
// (and an authenticator code, when it has a second factor) before the server begins the link:
// the server asks with SSO_LINK_STEP_UP_REQUIRED or SSO_LINK_MFA_REQUIRED, and only then does
// this show the fields and send them.

// The begin's refusals, by extensions.code. SSO_LINK_SESSION_REQUIRED and
// SSO_LINK_PASSWORD_REQUIRED are both answered by signing in again with a password.
const LINK_ERROR_KEYS: Record<string, string> = {
  SSO_LINK_NO_CONNECTION: 'linkSsoErrorNoConnection',
  SSO_LINK_ALREADY_LINKED: 'linkSsoErrorAlreadyLinked',
  SSO_LINK_NOT_ALLOWED: 'linkSsoErrorNotAllowed',
  SSO_LINK_PASSWORD_REQUIRED: 'linkSsoErrorPasswordRequired',
  SSO_LINK_SESSION_REQUIRED: 'linkSsoSessionEnded',
  SSO_LINK_STEP_UP_FAILED: 'linkSsoErrorStepUpFailed',
  SSO_LINK_STEP_UP_REQUIRED: 'linkSsoStepUpExplain',
  SSO_LINK_MFA_REQUIRED: 'linkSsoStepUpMfaExplain',
};
const SIGN_IN_AGAIN = new Set(['SSO_LINK_SESSION_REQUIRED', 'SSO_LINK_PASSWORD_REQUIRED']);
// The step-up the server asked for: the password, or the password and a code.
type StepUp = 'none' | 'password' | 'mfa';

export function LinkSsoAccount() {
  const { t } = useTranslation('userMenu');
  const { identityToken, signInMethod, logout } = useAuth();
  const [error, setError] = useState<string | null>(null);
  const [signInAgain, setSignInAgain] = useState(false);
  const [busy, setBusy] = useState(false);
  const [stepUp, setStepUp] = useState<StepUp>('none');
  const [password, setPassword] = useState('');
  const [mfaCode, setMfaCode] = useState('');

  // The context recomputes on state changes, not on the clock: a token it still reports can
  // have lapsed since, so the expiry is read again here.
  const usable =
    signInMethod === 'password' && identityToken !== null && !isExpired(identityToken, 0);

  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!usable || identityToken === null) {
      setSignInAgain(true);
      return;
    }
    setError(null);
    setBusy(true);
    try {
      const url = await startSsoLink(
        identityToken,
        stepUp === 'none' ? undefined : { password, mfaCode: stepUp === 'mfa' ? mfaCode : undefined },
      );
      // Left busy: the page is about to be replaced by the provider's.
      window.location.assign(url);
    } catch (err) {
      if (err instanceof SsoLinkUpgradeInProgressError) {
        setError(t('linkSsoErrorUpgradeInProgress'));
        setBusy(false);
        return;
      }
      const code = serverErrorCode(err);
      if (code && SIGN_IN_AGAIN.has(code)) setSignInAgain(true);
      if (code === 'SSO_LINK_STEP_UP_REQUIRED' && stepUp === 'none') {
        setStepUp('password');
        setBusy(false);
        return;
      }
      if (code === 'SSO_LINK_MFA_REQUIRED') {
        setStepUp('mfa');
        if (stepUp === 'none' || stepUp === 'password') {
          setBusy(false);
          return;
        }
      }
      const key = code ? LINK_ERROR_KEYS[code] : undefined;
      setError(key ? t(key) : errMessage(err));
      setBusy(false);
    }
  };

  if (!usable || signInAgain) {
    const fallback = signInMethod === 'sso' ? t('linkSsoErrorPasswordRequired') : t('linkSsoSessionEnded');
    return (
      <div className="space-y-4">
        <p className="text-sm text-foreground">{error ?? fallback}</p>
        <div className="flex gap-2">
          <Button onClick={() => void logout()}>{t('linkSsoSignInAgain')}</Button>
        </div>
      </div>
    );
  }

  if (stepUp !== 'none') {
    return (
      <form className="space-y-4" onSubmit={(e) => void submit(e)}>
        {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
        <p className="text-sm text-muted-foreground">
          {t(stepUp === 'mfa' ? 'linkSsoStepUpMfaExplain' : 'linkSsoStepUpExplain')}
        </p>
        <FormField label={t('linkSsoPasswordLabel')} htmlFor="link-sso-password">
          <Input
            id="link-sso-password"
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
        </FormField>
        {stepUp === 'mfa' && (
          <FormField label={t('linkSsoMfaCodeLabel')} htmlFor="link-sso-mfa-code">
            <Input
              id="link-sso-mfa-code"
              autoComplete="one-time-code"
              value={mfaCode}
              onChange={(e) => setMfaCode(e.target.value)}
            />
          </FormField>
        )}
        <div className="flex gap-2">
          <Button type="submit" loading={busy} disabled={busy || !password || (stepUp === 'mfa' && !mfaCode)}>
            {t('linkSsoContinue')}
          </Button>
        </div>
      </form>
    );
  }

  return (
    <div className="space-y-4">
      {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
      <p className="text-sm text-muted-foreground">{t('linkSsoExplain')}</p>
      <div className="flex gap-2">
        <Button onClick={() => void submit()} loading={busy} disabled={busy}>
          {t('linkSsoContinue')}
        </Button>
      </div>
    </div>
  );
}
