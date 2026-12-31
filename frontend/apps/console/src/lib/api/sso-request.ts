// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One request for SAML and SCIM. The release before serves none of it, so during an upgrade the
// refusal of an older pod says, in the user's language, that this is available after the upgrade.
// It does serve setIdpRoleMappings, but not the argument that keeps one person from undoing
// another's change; the save waits for the upgrade rather than going without it.
import { gql, type TypedDocument } from '@devicechain/client';
import { servedAfterUpgrade, unservedArgument, unservedField } from './rolling-upgrade';

const UNSERVED = new RegExp(
  [unservedField('(?:Query|Mutation)', '\\w+'), unservedArgument('Mutation', 'setIdpRoleMappings', 'expectedMappings')].map((r) => r.source).join('|'),
);

// gql decides from V whether variables are optional; here they are always given.
type Send = <R, V>(area: 'user-management/admin', document: TypedDocument<R, V>, variables: V, options: { identity: true }) => Promise<R>;

export function ssoRequest<R, V>(document: TypedDocument<R, V>, variables: V): Promise<R> {
  return servedAfterUpgrade(UNSERVED, () => (gql as Send)('user-management/admin', document, variables, { identity: true }));
}
