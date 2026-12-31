// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One request for SAML and SCIM. The release before serves none of it, so during an upgrade the
// refusal of an older pod says, in the user's language, that this is available after the upgrade.
import { gql, type TypedDocument } from '@devicechain/client';
import { servedAfterUpgrade, unservedField } from './rolling-upgrade';

const UNSERVED = unservedField('(?:Query|Mutation)', '\\w+');

// gql decides from V whether variables are optional; here they are always given.
type Send = <R, V>(area: 'user-management/admin', document: TypedDocument<R, V>, variables: V, options: { identity: true }) => Promise<R>;

export function ssoRequest<R, V>(document: TypedDocument<R, V>, variables: V): Promise<R> {
  return servedAfterUpgrade(UNSERVED, () => (gql as Send)('user-management/admin', document, variables, { identity: true }));
}
