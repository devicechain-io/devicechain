// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

export interface BoardFreshness {
  lastUpdated: number | null;
  stale: boolean;
  canRefresh: boolean;
}

// One entry per active feed. A successful poll cannot clear a different feed's failure.
// Scope changes and unmounts release their entries along with their subscriptions.
export class BoardRefresh {
  private readonly feeds = new Set<{
    reload?: () => void;
    updated: number | null;
    failed: boolean;
  }>();
  private readonly listeners = new Set<() => void>();
  private state: BoardFreshness = { lastUpdated: null, stale: false, canRefresh: false };

  readonly snapshot = (): BoardFreshness => this.state;

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  refresh(): void {
    for (const feed of this.feeds) feed.reload?.();
  }

  watch(reload?: () => void): { settle: (outcome: 'ready' | 'failed' | 'unavailable') => void; dispose: () => void } {
    const feed = { reload, updated: null as number | null, failed: false };
    this.feeds.add(feed);
    this.publish();
    return {
      settle: (outcome) => {
        if (!this.feeds.has(feed)) return;
        feed.failed = outcome === 'failed';
        if (outcome === 'ready') feed.updated = Date.now();
        if (outcome === 'unavailable') feed.updated = null;
        this.publish();
      },
      dispose: () => {
        this.feeds.delete(feed);
        this.publish();
      },
    };
  }

  private publish(): void {
    let lastUpdated: number | null = null;
    let stale = false;
    let canRefresh = false;
    for (const feed of this.feeds) {
      if (feed.updated !== null) lastUpdated = Math.max(lastUpdated ?? feed.updated, feed.updated);
      stale ||= feed.failed;
      canRefresh ||= feed.reload !== undefined;
    }
    if (lastUpdated === this.state.lastUpdated && stale === this.state.stale && canRefresh === this.state.canRefresh) return;
    this.state = { lastUpdated, stale, canRefresh };
    for (const listener of this.listeners) listener();
  }
}
