// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A token input for entity create forms (ADR-042 P3): a text field that fills itself
// from the entity's name through the type's mask until the user types an ID of their
// own, plus a "regenerate" button, inline validation against the backend security
// grammar, and an optional debounced availability check. Masks are advisory — the backend enforces only the grammar
// — so a non-conforming (but grammar-valid) token is allowed; the mask drives
// generation and the pattern hint, not a hard block.

import { useEffect, useRef, useState } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { AlertCircle, Check, Loader2, RefreshCw } from 'lucide-react';
import { MAX_TOKEN_LEN, generateToken, isValidToken, normalizeToken, resolveMask } from '@devicechain/client';
import { Input } from '@/components/ui/input';
import { Button } from '@/components/ui/button';
import { useAuth } from '@/auth/AuthProvider';
import { getTokenMasks, type TokenMasks } from '@/lib/token-masks';
import type { EntityType } from '@/lib/entity-types';
import { isCreateAddress } from '@/lib/create-address';

// Room for a mask's own prefix and suffix inside the 128 characters a token may have.
const MAX_SEED_LEN = 60;
const MAX_ATTEMPTS = 9;

/** "Bürogebäude 2" → "burogebaude-2"; undefined when nothing of the name can go in an ID. */
function seedSlug(seed: string | undefined): string | undefined {
  const plain = (seed ?? '').normalize('NFKD').replace(/\p{M}/gu, '');
  return normalizeToken(plain).slice(0, MAX_SEED_LEN) || undefined;
}

type Availability = 'idle' | 'checking' | 'available' | 'taken';

export interface TokenFieldProps {
  /**
   * The entity type whose mask drives generation. A closed vocabulary (ADR-042
   * P3): the string IS the operator's mask key, so a typo here would silently
   * fall through to the "default" mask rather than fail.
   */
  entityType: EntityType;
  value: string;
  onChange: (value: string) => void;
  /**
   * A human string (usually the entity's name) the token is filled in from. While it has
   * one, the field follows it, until the user edits the token.
   */
  seed?: string;
  /** Returns true when the token is free. Enables the taken/available indicator. */
  checkAvailability?: (token: string) => Promise<boolean>;
  id?: string;
  disabled?: boolean;
  /** Fill in a token even while `seed` is empty, for forms with no name to take it from. */
  autoGenerate?: boolean;
  /** The record's page is `list/:id` beside a create page at `list/new`, so "new" is not an ID. */
  besideCreatePage?: boolean;
}

export function TokenField({
  entityType,
  value,
  onChange,
  seed,
  checkAvailability,
  id,
  disabled,
  autoGenerate,
  besideCreatePage = false,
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

  // The last token this field filled in. The field may replace it; it never replaces one
  // the user typed, not even one that reads the same.
  const minted = useRef('');
  const typed = useRef(false);
  const attempt = useRef(1);
  // One set of random draws per field, so a mask with a random part does not change it on
  // every letter of the name.
  const draws = useRef<number[]>([]);
  const mint = (n: number) => {
    let i = 0;
    const token = generateToken(mask ?? '', {
      seed: seedSlug(seed),
      random: () => (draws.current[i++] ??= Math.random()),
    });
    // Shortened first, so that the number does not make it longer than an ID may be.
    return n > 1 ? `${token.slice(0, MAX_TOKEN_LEN - 2)}-${n}` : token;
  };
  const fill = (n: number) => {
    if (besideCreatePage && isCreateAddress(mint(n))) n += 1;
    typed.current = false;
    attempt.current = n;
    minted.current = mint(n);
    onChange(minted.current);
  };

  const invalid = value.length > 0 && !isValidToken(value);
  const reserved = besideCreatePage && isCreateAddress(value);

  // Debounced availability check: only for a non-empty, grammar-valid token.
  useEffect(() => {
    if (!checkAvailability || value.length === 0 || invalid || reserved) {
      setAvailability('idle');
      return;
    }
    setAvailability('checking');
    let alive = true;
    const timer = setTimeout(async () => {
      try {
        const free = await checkAvailability(value);
        if (!alive) return;
        // "pump-4" exists: offer "pump-4-2" rather than leave the user to think of one.
        if (!free && !typed.current && value === minted.current && attempt.current < MAX_ATTEMPTS) fill(attempt.current + 1);
        else setAvailability(free ? 'available' : 'taken');
      } catch {
        if (alive) setAvailability('idle');
      }
    }, 350);
    return () => {
      alive = false;
      clearTimeout(timer);
    };
  }, [value, invalid, reserved, checkAvailability]);

  const regenerate = () => {
    draws.current = [];
    fill(1);
  };

  const wanted = !!mask && !disabled && (autoGenerate || !!seed?.trim());
  useEffect(() => {
    if (value !== '' && (typed.current || value !== minted.current)) return;
    if (wanted) fill(1);
    else if (value !== '' && mask) onChange('');
    // Runs when the name or the mask changes, not when the user clears the field to type.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [wanted, mask, seed]);

  return (
    <div className="space-y-1">
      <div className="flex gap-2">
        <div className="relative flex-1">
          <Input
            id={id}
            value={value}
            disabled={disabled}
            aria-invalid={invalid || reserved || availability === 'taken'}
            className="pr-8"
            onChange={(e) => {
              typed.current = e.target.value !== '';
              onChange(e.target.value);
            }}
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
      ) : reserved ? (
        <p className="text-xs text-destructive">{t('idReserved')}</p>
      ) : availability === 'taken' ? (
        <p className="text-xs text-destructive">{t('tokenTaken')}</p>
      ) : masksUnavailable ? (
        // Deliberately ahead of the pattern hint: showing the built-in pattern as
        // though it were the operator's is the misinformation being fixed.
        <p className="text-xs text-warning">{t('tokenMasksUnavailable')}</p>
      ) : mask && mask !== '{slug}' ? (
        <p className="text-xs text-muted-foreground">
          <Trans
            i18nKey="tokenPattern"
            t={t}
            values={{ mask }}
            components={{ mask: <span className="font-mono" /> }}
          />
        </p>
      ) : (
        <p className="text-xs text-muted-foreground">{t('idHint')}</p>
      )}
    </div>
  );
}
