// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n from 'i18next';

// How a record is called on screen: by its name, or by its ID when it has none.

export type NamedRecord = { token: string; name?: string | null };

export function recordName({ token, name }: NamedRecord): string {
  return name?.trim() || token;
}

/** The name with the ID behind it, for a line in a picker. */
export function recordLabel(record: NamedRecord): string {
  const name = recordName(record);
  return name === record.token ? name : `${name} (${record.token})`;
}

/** The same with the name in quotes, for a question. The question's own text has no quotes. */
export function quotedRecord(record: NamedRecord): string {
  const name = recordName(record);
  const quoted = i18n.t('common:quoted', { name });
  return name === record.token ? quoted : `${quoted} (${record.token})`;
}
