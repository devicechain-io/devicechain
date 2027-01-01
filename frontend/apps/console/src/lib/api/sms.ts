// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { gql } from '@devicechain/client';
import { graphql } from '@/gql/notification-management';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';

const SMS_PREVIEW = graphql(`
  query SmsPreview {
    smsPreview {
      available
      dailyLimit
      usedToday
    }
  }
`);

// Distinguish a tenant outside the preview (null) from an older pod (undefined).
export async function readSmsPreview() {
  try {
    return (await gql('notification-management', SMS_PREVIEW)).smsPreview;
  } catch (err) {
    if (!refusedAsUnserved(err, [unservedField('Query', 'smsPreview')])) throw err;
    return undefined;
  }
}

const SMS_ATTEMPTS = graphql(`
  query SmsAttempts($criteria: NotificationAttemptSearchCriteria!) {
    notificationAttempts(criteria: $criteria) {
      results {
        id
        attemptedAt
        channelType
        status
        errorCode
      }
    }
  }
`);

export async function recentSmsAttempts(channelToken: string) {
  const criteria = { channelToken, pageNumber: 1, pageSize: 10 };
  const data = await gql('notification-management', SMS_ATTEMPTS, { criteria });
  return data.notificationAttempts.results.filter((a) => a.channelType === 'sms');
}
