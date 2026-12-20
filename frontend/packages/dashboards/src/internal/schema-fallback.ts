// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

const RETRY_MIN_MS = 55_000;
const RETRY_JITTER_MS = 10_000;
// The longest a reader waits for another reader's capability check before going on by itself.
const PROBE_WAIT_MS = 3_000;

interface SchemaState {
  retryAt?: number;
  probe?: Promise<void>;
}

/** One capability of one service, shared by callers with different request variables. */
export class SchemaFallback {
  private state: SchemaState;

  constructor(probeInitially = true) {
    this.state = probeInitially ? { retryAt: 0 } : {};
  }

  reset(): void {
    this.state = { retryAt: 0 };
  }

  /** Reserve the first retry after a refusal before starting any asynchronous work. */
  begin({ canStayIdle = false } = {}) {
    const state = this.state;
    if (state.probe || (state.retryAt !== undefined && Date.now() < state.retryAt)) return;

    let release: (() => void) | undefined;
    let timeout: ReturnType<typeof setTimeout> | undefined;
    if (state.retryAt !== undefined) state.probe = new Promise<void>((resolve) => { release = resolve; });
    const finish = () => {
      if (!release) return;
      clearTimeout(timeout);
      state.probe = undefined;
      release();
      release = undefined;
    };
    // A valid stream can be quiet indefinitely. Let later openings test the schema again.
    if (canStayIdle && release) timeout = setTimeout(finish, RETRY_MIN_MS + RETRY_JITTER_MS);
    return {
      probing: state.retryAt !== undefined,
      supported: () => {
        state.retryAt = undefined;
        finish();
      },
      refused: () => {
        // Ignore late answers from requests already in flight when this refusal was learned.
        if (this.state === state) this.state = { retryAt: Date.now() + RETRY_MIN_MS + Math.random() * RETRY_JITTER_MS };
        finish();
      },
      finish,
    };
  }

  async read<T>(preferred: (probing: boolean) => Promise<T>, legacy: () => Promise<T>, refuses: (err: unknown) => boolean): Promise<T> {
    // Share only the capability decision. Each reader still needs its own result.
    const attempt = this.begin();
    if (!attempt) {
      const pending = this.state.probe;
      if (pending) await waitFor(pending, PROBE_WAIT_MS);
      if (this.state.retryAt !== undefined && Date.now() < this.state.retryAt) return legacy();
      // The probe ended without an answer (or is slow): go on in parallel, never one after another.
      return this.follow(preferred, legacy, refuses);
    }
    try {
      const result = await preferred(attempt.probing);
      attempt.supported();
      return result;
    } catch (err) {
      if (!refuses(err)) throw err;
      attempt.refused();
    } finally {
      attempt.finish();
    }
    return legacy();
  }

  /** A reader that is not the probe: it may still learn the answer, but nobody waits for it. */
  private async follow<T>(preferred: (probing: boolean) => Promise<T>, legacy: () => Promise<T>, refuses: (err: unknown) => boolean): Promise<T> {
    const state = this.state;
    try {
      const result = await preferred(true);
      if (this.state === state) state.retryAt = undefined;
      return result;
    } catch (err) {
      if (!refuses(err)) throw err;
      if (this.state === state) this.state = { retryAt: Date.now() + RETRY_MIN_MS + Math.random() * RETRY_JITTER_MS };
    }
    return legacy();
  }
}

/** Wait for a promise, but never longer than ms. */
function waitFor(promise: Promise<void>, ms: number): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    void promise.then(() => { clearTimeout(timer); resolve(); });
  });
}

/** Match validation errors from GraphQL, schema negotiation, or a subscription. */
export function matchesSchemaRefusal(err: unknown, message: RegExp): boolean {
  if (Array.isArray(err)) return err.some((entry) => matchesSchemaRefusal(entry, message));
  if (!err || typeof err !== 'object') return false;
  const e = err as {
    status?: number;
    kind?: string;
    message?: unknown;
    errors?: unknown;
    graphQLErrors?: unknown;
    path?: readonly unknown[];
    extensions?: { code?: unknown };
  };
  if (e.status !== undefined && e.status !== 200 && e.status !== 400 && e.status !== 422) return false;
  if (e.kind !== undefined && e.kind !== 'unsupported') return false;
  if (e.extensions?.code === 'FORBIDDEN' || e.extensions?.code === 'UNAUTHENTICATED') return false;
  if (e.errors || e.graphQLErrors) {
    return matchesSchemaRefusal(e.errors, message) || matchesSchemaRefusal(e.graphQLErrors, message);
  }
  if (typeof e.message !== 'string' || e.path?.length) return false;
  const match = e.message.search(message);
  return e.kind === 'unsupported' ? match >= 0 : match === 0;
}
