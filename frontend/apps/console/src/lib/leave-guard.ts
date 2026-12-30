// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What asks before unsaved work is left. A page with unsaved work sets it (useLeaveGuard), and
// whatever ends the page without a navigation, like signing out, asks it first.
type Ask = () => Promise<boolean>;
let ask: Ask | null = null;

export const mayLeave: Ask = () => (ask ? ask() : Promise.resolve(true));

/** Returns what takes it away again. */
export function askBeforeLeaving(question: Ask): () => void {
  ask = question;
  return () => {
    if (ask === question) ask = null;
  };
}
