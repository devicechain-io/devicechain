// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A token input for entity create forms (ADR-042 P3): a text field plus a
// "regenerate" button that mints a token from the entity type's mask, inline
// validation against the backend security grammar, and an optional debounced
// availability check. Masks are advisory — the backend enforces only the grammar
// — so a non-conforming (but grammar-valid) token is allowed; the mask drives
// generation and the pattern hint, not a hard block.

import { useEffect, useRef, useState } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { AlertCircle, Check, Loader2, RefreshCw } from 'lucide-react';
import { generateToken, isValidToken, resolveMask } from '@devicechain/client';
import { Input } from '@/components/ui/input';
import { Button } from '@/components/ui/button';
import { useAuth } from '@/auth/AuthProvider';
import { getTokenMasks, type TokenMasks } from '@/lib/token-masks';
import type { EntityType } from '@/lib/entity-types';

type Availability = 'idle' | 'checking' | 'available' | 'taken';

interface TokenFieldProps {
  /**
   * The entity type whose mask drives generation. A closed vocabulary (ADR-042
   * P3): the string IS the operator's mask key, so a typo here would silently
   * fall through to the "default" mask rather than fail.
   */
  entityType: EntityType;
  value: string;
  onChange: (value: string) => void;
  /** A human string (usually the entity's name) used to fill {slug} placeholders. */
  seed?: string;
  /** Returns true when the token is free. Enables the taken/available indicator. */
  checkAvailability?: (token: string) => Promise<boolean>;
  /** Fallback placeholder shown until the mask resolves. */
  placeholder?: string;
  id?: string;
  disabled?: boolean;
  /**
   * Mint a token from the mask once, as soon as the mask is known, when the field is still empty.
   * For forms where the token is only an identifier the user has no reason to choose: left empty
   * the field shows the raw pattern (e.g. `{slug}`) as its placeholder and the form stays blocked
   * until the user replaces it by hand. Only ever fills an EMPTY field, once, and never
   * overwrites what the user has typed.
   */
  autoGenerate?: boolean;
}

export function TokenField({
  entityType,
  value,
  onChange,
  seed,
  checkAvailability,
  placeholder,
  id,
  disabled,
  autoGenerate,
}: TokenFieldProps) {
  const { t } = useTranslation('common');
  const { isAuthenticated, isIdentityAuthenticated } = useAuth();
  // 🔑 ONE piece of state, three meanings, because two booleans derived from the same
  // read can disagree and this one must not: `undefined` = not read yet, `null` = the
  // read FAILED, an object = the masks. Storing "the mask string" and "did it fail"
  // separately would let a future edit set one and forget the other, and the failure
  // mode of that is a field confidently showing a pattern it could not read.
  const [masks, setMasks] = useState<TokenMasks | undefined>(undefined);
  const [availability, setAvailability] = useState<Availability>('idle');

  // Generate from the built-in default even when the read failed — a create form must
  // never be blocked on an advisory template, and the grammar is enforced server-side.
  // The fix is that the guess is now VISIBLE, not that it stopped happening.
  const mask = masks === undefined ? null : resolveMask(masks ?? {}, entityType);
  const masksUnavailable = masks === null;

  // Resolve the masks once (cached across fields).
  useEffect(() => {
    let alive = true;
    void getTokenMasks({ isAuthenticated, isIdentityAuthenticated }).then((read) => {
      if (alive) setMasks(read);
    });
    return () => {
      alive = false;
    };
  }, [isAuthenticated, isIdentityAuthenticated]);

  const invalid = value.length > 0 && !isValidToken(value);

  // Debounced availability check: only for a non-empty, grammar-valid token.
  useEffect(() => {
    if (!checkAvailability || value.length === 0 || invalid) {
      setAvailability('idle');
      return;
    }
    setAvailability('checking');
    let alive = true;
    const timer = setTimeout(async () => {
      try {
        const free = await checkAvailability(value);
        if (alive) setAvailability(free ? 'available' : 'taken');
      } catch {
        if (alive) setAvailability('idle');
      }
    }, 350);
    return () => {
      alive = false;
      clearTimeout(timer);
    };
  }, [value, invalid, checkAvailability]);

  const autoDone = useRef(false);
  const regenerateRef = useRef<() => Promise<void>>(async () => {});

  const regenerate = async () => {
    if (!mask) return;
    let candidate = generateToken(mask, { seed });
    // Best-effort re-roll if the minted token is already taken.
    if (checkAvailability) {
      for (let i = 0; i < 5; i++) {
        try {
          if (await checkAvailability(candidate)) break;
        } catch {
          break;
        }
        candidate = generateToken(mask, { seed });
      }
    }
    onChange(candidate);
  };
  regenerateRef.current = regenerate;

  useEffect(() => {
    if (!autoGenerate || autoDone.current || !mask || value !== '') return;
    autoDone.current = true;
    void regenerateRef.current();
    // Once per field: `value` and `mask` are read at the moment the mask first resolves.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoGenerate, mask]);

  return (
    <div className="space-y-1">
      <div className="flex gap-2">
        <div className="relative flex-1">
          <Input
            id={id}
            value={value}
            disabled={disabled}
            placeholder={mask ?? placeholder}
            aria-invalid={invalid || availability === 'taken'}
            className="pr-8"
            onChange={(e) => onChange(e.target.value)}
          />
          <span className="pointer-events-none absolute right-2 top-1/2 -translate-y-1/2">
            {availability === 'checking' && (
              <Loader2 className="size-4 animate-spin text-muted-foreground" />
            )}
            {availability === 'available' && <Check className="size-4 text-success" />}
            {availability === 'taken' && <AlertCircle className="size-4 text-destructive" />}
          </span>
        </div>
        <Button
          type="button"
          variant="outline"
          size="icon"
          disabled={disabled || !mask}
          onClick={regenerate}
          tooltip={t('generateToken')}
          aria-label={t('generateToken')}
        >
          <RefreshCw className="size-4" />
        </Button>
      </div>
      {invalid ? (
        <p className="text-xs text-destructive">{t('tokenInvalid')}</p>
      ) : availability === 'taken' ? (
        <p className="text-xs text-destructive">{t('tokenTaken')}</p>
      ) : masksUnavailable ? (
        // Deliberately ahead of the pattern hint: showing the built-in pattern as
        // though it were the operator's is the misinformation being fixed.
        <p className="text-xs text-warning">{t('tokenMasksUnavailable')}</p>
      ) : mask ? (
        <p className="text-xs text-muted-foreground">
          <Trans
            i18nKey="tokenPattern"
            t={t}
            values={{ mask }}
            components={{ mask: <span className="font-mono" /> }}
          />
        </p>
      ) : null}
    </div>
  );
}
