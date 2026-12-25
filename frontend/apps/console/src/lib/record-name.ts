// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// How a record is called on screen: by its name, or by its ID when it has none.

export type NamedRecord = { token: string; name?: string | null };

export function recordName({ token, name }: NamedRecord): string {
  return name?.trim() || token;
}

/** The name with the ID behind it, for a question where picking the wrong record hurts. */
export function recordLabel(record: NamedRecord): string {
  const name = recordName(record);
  return name === record.token ? name : `${name} (${record.token})`;
}
