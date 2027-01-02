// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The connectivity helper: a ready-to-run mosquitto_pub or curl that sends this device's
// first measurement. The commands come from connectSnippet.ts, whose output the platform's
// own ingest tests run (see that file); this panel only decides WHETHER to offer one.
//
// 🔴 IT OFFERS NO COMMAND THE PLATFORM WOULD DISCARD. Two states would make any command
// a silent failure, so each shows what to fix instead of a snippet:
//   - a disabled device: its events are refused on arrival, and nothing tells the sender;
//   - no usable credential: the default device-auth mode requires one on every event and
//     on every MQTT connection, so a command without one is refused, and a disabled or
//     expired credential is refused the same way.
// An unassigned device is NOT one of them: its events are stored, with no assignment.
//
// 🔴 It is mounted only for a caller with device:write, like the Credentials tab, which is
// the authority listing credentials is gated on server-side. The command never carries a
// secret: an MQTT_BASIC password and an ACCESS_TOKEN are stored only as digests and were
// shown once when they were set, so the command holds a visible placeholder for either.
import '@/i18n/lazy/devices';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Copy } from 'lucide-react';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { IconButton } from '@/components/ui/icon-button';
import { SegmentedControl } from '@/components/ui/segmented-control';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { useToast } from '@/components/ui/toast';
import { Notice } from '@/components/ui/notice';
import { useQuery } from '@/lib/hooks/use-query';
import { listDeviceCredentials } from '@/lib/api/credentials';
import { getDeviceMetricVocabulary } from '@/lib/api/device-management';
import {
  CA_FILE,
  exampleMeasurements,
  httpCommand,
  httpUplinkCommand,
  LOCAL_MQTT_PORT,
  MQTT_PORT,
  mqttCommand,
  mqttUplinkCommand,
  PAYLOAD_FILE,
  PLACEHOLDER,
  usableCredential,
  type SnippetInput,
} from '@/routes/devices/connectSnippet';

const TRANSPORTS = ['mqtt', 'http'] as const;
type Transport = (typeof TRANSPORTS)[number];
const TRANSPORT_LABEL_KEYS = { mqtt: 'connectTransportMqtt', http: 'connectTransportHttp' } as const;
// What is sent: the DeviceChain event JSON, or the device's own bytes for its type's decoder.
const KINDS = ['event', 'payload'] as const;
type Kind = (typeof KINDS)[number];
const KIND_LABEL_KEYS = { event: 'connectKindEvent', payload: 'connectKindPayload' } as const;

// Older and default-off deployments can return the SPA fallback here. A missing
// or unreadable file leaves the ordinary MQTT command available on its own.
async function mqttWebSocketUrl(): Promise<string | null> {
  const response = await fetch('/console-settings/settings.json', { cache: 'no-store' });
  if (!response.ok || response.headers.get('content-type')?.startsWith('text/html')) return null;
  const settings = await response.json();
  const url = settings?.mqttWebSocketUrl;
  return typeof url === 'string' && /^wss:\/\/[a-z0-9.-]+\/mqtt$/.test(url) ? url : null;
}

export function DeviceConnectPanel({ deviceToken, deviceEnabled }: { deviceToken: string; deviceEnabled: boolean }) {
  const { t } = useTranslation('devices');
  const { claims } = useAuth();
  const tenant = claims?.tenant ?? '';
  const { toast } = useToast();
  const [transport, setTransport] = useState<Transport>('mqtt');
  const [kind, setKind] = useState<Kind>('event');
  const [picked, setPicked] = useState('');

  const creds = useQuery(() => listDeviceCredentials(deviceToken), [deviceToken]);
  const vocab = useQuery(() => getDeviceMetricVocabulary(deviceToken), [deviceToken]);

  const { current: wssUrl } = useQuery(mqttWebSocketUrl, []);

  const usable = useMemo(() => {
    const now = new Date();
    return (creds.data ?? []).flatMap((c) =>
      usableCredential(c, now)
        ? [{ token: c.token, credentialType: c.credentialType, credentialId: c.credentialId }]
        : [],
    );
  }, [creds.data]);

  if (!deviceEnabled) {
    return (
      <Notice role="status" title={t('connectDisabledTitle')}>{t('connectDisabledBody')}</Notice>
    );
  }
  if ((creds.loading && !creds.data) || (vocab.loading && vocab.data === undefined)) {
    return <LoadingState description={t('connectLoading')} />;
  }
  if (creds.error && !creds.data) return <ErrorState description={creds.error} onRetry={creds.refetch} />;
  if (vocab.error && vocab.data === undefined) return <ErrorState description={vocab.error} onRetry={vocab.refetch} />;
  if (usable.length === 0) {
    return <Notice role="status" title={t('connectNoCredentialTitle')}>{t('connectNoCredentialBody')}</Notice>;
  }

  const chosen = usable.find((c) => c.token === picked) ?? usable[0];
  // A calculated metric is computed by the platform and a device-sent value under its
  // key is dropped, so the example a device is told to copy must not include it.
  const metrics = (vocab.data ?? []).filter((m) => !m.calculated);
  const input: SnippetInput = {
    tenant,
    deviceToken,
    credential: {
      credentialType: chosen.credentialType,
      // The token cannot be read back (the list returns only a fingerprint), so the
      // command shows where it goes.
      credentialId: chosen.credentialType === 'ACCESS_TOKEN' ? PLACEHOLDER.accessToken : chosen.credentialId,
    },
    metrics,
  };
  const example = exampleMeasurements(metrics);
  const raw = kind === 'payload';
  const builders = {
    event: { mqtt: mqttCommand, http: httpCommand },
    payload: { mqtt: mqttUplinkCommand, http: httpUplinkCommand },
  } as const;
  const command = builders[kind][transport](input);

  const copy = async (text: string) => {
    try {
      if (!navigator.clipboard) throw new Error('clipboard unavailable');
      await navigator.clipboard.writeText(text);
      toast(t('copiedToClipboard'));
    } catch {
      toast(t('connectCopyFailed'), 'error');
    }
  };

  return (
    <div className="space-y-4">
      <p className="text-sm text-muted-foreground">{t('connectIntro')}</p>
      <div className="flex flex-wrap items-end gap-4">
        <SegmentedControl<Kind>
          ariaLabel={t('connectKindLabel')}
          value={kind}
          onValueChange={setKind}
          options={KINDS.map((v) => ({ value: v, label: t(KIND_LABEL_KEYS[v]) }))}
        />
        <SegmentedControl<Transport>
          ariaLabel={t('connectTransportLabel')}
          value={transport}
          onValueChange={setTransport}
          options={TRANSPORTS.map((v) => ({ value: v, label: t(TRANSPORT_LABEL_KEYS[v]) }))}
        />
        {usable.length > 1 && (
          <div className="w-72">
            <FormField label={t('connectCredentialLabel')}>
              <Combobox
                options={usable.map((c) => ({ value: c.token, label: `${c.token} (${t(`credentialType_${c.credentialType}`)})` }))}
                value={chosen.token}
                onChange={setPicked}
                allowClear={false}
              />
            </FormField>
          </div>
        )}
      </div>

      <div className="relative">
        <pre
          data-testid="connect-command"
          data-shot-mask
          className="overflow-x-auto rounded-md border border-border bg-muted/40 p-3 pr-10 font-mono text-xs text-foreground"
        >
          {command}
        </pre>
        <IconButton
          label={t('connectCopyAriaLabel')}
          variant="quiet"
          size="xs"
          className="absolute right-2 top-2"
          onClick={() => void copy(command)}
        >
          <Copy size={13} />
        </IconButton>
      </div>

      {transport === 'mqtt' && wssUrl && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span>{t('connectWebSocketTitle')}</span>
          <code className="break-all">{wssUrl}</code>
          <Button type="button" variant="link" size="inline" onClick={() => void copy(wssUrl)}>
            {t('connectWebSocketCopy')}
          </Button>
          <span className="text-muted-foreground">{t('connectWebSocketCredential')}</span>
        </div>
      )}

      <ul className="list-disc space-y-1 pl-5 text-xs text-muted-foreground">
        <li>{t('connectShell')}</li>
        <li>{t('connectPlaceholderInstance', { placeholder: PLACEHOLDER.instanceId })}</li>
        {transport === 'mqtt' ? (
          <>
            <li>{t('connectPlaceholderMqttHost', {
                  placeholder: PLACEHOLDER.mqttHost,
                  port: MQTT_PORT,
                  localPort: LOCAL_MQTT_PORT,
                  ca: CA_FILE,
                })}</li>
            <li>{t('connectMqttClientId')}</li>
          </>
        ) : (
          <li>{t('connectPlaceholderIngestHost', { placeholder: PLACEHOLDER.ingestHost })}</li>
        )}
        {chosen.credentialType === 'MQTT_BASIC' && (
          <li>{t('connectPlaceholderPassword', { placeholder: PLACEHOLDER.password })}</li>
        )}
        {chosen.credentialType === 'ACCESS_TOKEN' && (
          <li>{t('connectPlaceholderAccessToken', { placeholder: PLACEHOLDER.accessToken })}</li>
        )}
        {raw ? (
          <>
            <li>{t('connectPayloadFile', { file: PAYLOAD_FILE })}</li>
            <li>{t('connectPayloadDecoder')}</li>
            {transport === 'http' && <li>{t('connectPayloadHttpJson')}</li>}
            <li>{transport === 'mqtt' ? t('connectPayloadMqttSetting') : t('connectPayloadHttpSetting')}</li>
            <li>{transport === 'mqtt' ? t('connectPayloadMqttOutcome') : t('connectPayloadHttpOutcome')}</li>
          </>
        ) : (
          <>
            <li>
              {example.fallback
                ? t('connectExampleFallback')
                : example.omitted > 0
                  ? t('connectExamplePartial', { count: example.omitted })
                  : t('connectExamplePublished')}
            </li>
            <li>{t('connectAcceptedIsNotStored')}</li>
          </>
        )}
      </ul>
    </div>
  );
}

