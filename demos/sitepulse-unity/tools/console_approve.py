#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
The console half of Act 2's approval: the shift supervisor signs in to the console (password, then authenticator code), opens the waiting
proposal on the Approvals page and clicks Approve, and that click is recorded at 1920x1080 for the film (cut between shots 9 and 9b).

    console_approve.py --secrets <file> --token <proposal token> --out <take out> [--lead 3.0] [--hold 6.0]

It is started by approval_take.py operator --console-approve once the proposal is waiting. It signs in first (not recorded), opens
/approvals/command-delivery/<token>, starts the clip, holds <lead> seconds on the request, glides to Approve and clicks it, answers the
step-up prompt with a fresh code if the console asks for one, waits until the page shows the proposal approved, and holds <hold> seconds.

Output: <out>/console/s9-approve.mp4 and <out>/console/approve.json (the clip's UTC start and end and the UTC of the click), and the exit
status says what happened: 0 approved through the console; 3 failed before the click (the caller may approve another way); 4 failed after it.

The supervisor's password and authenticator secret come from --secrets (outside the repository); they are typed into the page and never
printed (every message passes through scrub()). The sign-in is not recorded. Run it with the recorder's venv (Playwright 1.48.0).
"""

import argparse
import datetime
import json
import os
import re
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import console_capture as cc  # noqa: E402
from approval_take import SUPERVISOR, totp  # noqa: E402

EXIT_OK, EXIT_BEFORE, EXIT_AFTER = 0, 3, 4
CLIP = "s9-approve"


def utc(ts):
    return datetime.datetime.fromtimestamp(ts, datetime.timezone.utc).isoformat()


def next_step(after_step, step=30, margin=8.0, clock=time.time, sleep=time.sleep):
    """Waits for an authenticator step later than <after_step> with at least <margin> seconds of it left, and returns it.

    The platform takes each code once: a second sign-in or step-up inside the step whose code was just used is refused as a replay.
    """
    while True:
        now = clock()
        cur = int(now // step)
        left = (cur + 1) * step - now
        if cur > after_step and left >= margin:
            return cur
        sleep(left + 0.2)


class Supervisor(cc.Console):
    def __init__(self, secrets, out_dir):
        self.totp_secret = secrets["totpSecret"]
        super().__init__(out_dir=out_dir, creds=(SUPERVISOR, secrets["supervisorPassword"]))
        self.secrets = (SUPERVISOR, secrets["supervisorPassword"], secrets["totpSecret"])

    def sign_in(self):
        """Password, then the authenticator code the account asks for. Not recorded."""
        p = self.page
        try:
            p.goto(self.url("/login"))
            p.fill("#email", self.email)
            if not p.is_visible("#password"):
                p.click("button[type=submit]")
                p.wait_for_selector("#password", state="visible", timeout=15000)
            p.fill("#password", self.password)
            p.click("button[type=submit]")
            p.wait_for_selector("#mfa-code", state="visible", timeout=20000)
            # a code is taken once: the take's own API sign-in is long past (it signs in again only on the fallback, after this), so the
            # current step will do, given a few seconds of it left to type and send the code
            self.used_step = next_step(int(time.time() // 30) - 1, margin=6.0)
            p.fill("#mfa-code", totp(self.totp_secret))
            p.click("button[type=submit]")
            p.wait_for_url(lambda u: "/login" not in u, timeout=30000)
            p.wait_for_load_state("networkidle")
        except Exception as e:  # noqa: BLE001
            raise cc.CaptureError("the supervisor did not sign in: " + cc.scrub(e, self.secrets).splitlines()[0])
        self.signed_in = True


def approve(con, token, lead, hold, clock=time.time):
    """Records the click. Returns (exit status, manifest)."""
    p = con.page
    p.goto(con.url("/approvals/command-delivery/" + token))
    p.wait_for_load_state("networkidle")
    button = p.get_by_role("button", name=re.compile(r"^Approve$"))
    button.wait_for(timeout=20000)
    p.wait_for_timeout(800)
    info = {"token": token, "clip": CLIP + ".mp4"}
    clicked = False
    with con.record_named(CLIP) as clip:
        con.hold(lead)
        try:
            # Approve opens a confirmation ("This is the final approval ... Continue?"); its own Approve button decides
            def click_and_confirm():
                con.point_click(button, clip, "Approve")
                dialog = p.locator("[role=alertdialog], [role=dialog]").last
                dialog.wait_for(state="visible", timeout=8000)
                p.wait_for_timeout(700)
                con.point_click(dialog.get_by_role("button", name=re.compile(r"^Approve$")), clip, "Confirm")
            click_and_confirm()
            clicked = True
            info["clickUtc"] = utc(clock())
            # the platform queues the command, or (a session older than the policy's step-up age) asks for a fresh second factor first:
            # the page then shows "Approving needs a fresh second factor" and a Verify code button, and the approval is done again after
            done = p.get_by_text(re.compile(r"queued for delivery", re.I)).first
            ask = p.get_by_text(re.compile(r"needs a fresh second factor", re.I)).first
            info["stepUp"] = False
            end = clock() + 30
            while clock() < end:
                if done.is_visible():
                    break
                if ask.is_visible() and not info["stepUp"]:
                    info["stepUp"] = True
                    con.point_click(p.get_by_role("button", name=re.compile(r"^Verify code$")).first, clip, "Verify code")
                    p.wait_for_selector("#step-up-code", state="visible", timeout=8000)
                    # not the code the sign-in used (a fresh session is not asked for one, so this wait is rare)
                    next_step(getattr(con, "used_step", int(clock() // 30)), margin=6.0)
                    p.type("#step-up-code", totp(con.totp_secret), delay=90)
                    p.keyboard.press("Enter")
                    p.wait_for_selector("#step-up-code", state="hidden", timeout=15000)
                    p.wait_for_timeout(600)
                    click_and_confirm()
                p.wait_for_timeout(250)
            else:
                raise cc.CaptureError("the console did not show the command queued")
            info["approvedUtc"] = utc(clock())
            con.hold(hold)
        except Exception as e:  # noqa: BLE001
            info["error"] = cc.scrub(e, con.secrets).splitlines()[0]
    info["clipStartUtc"], info["clipEndUtc"] = utc(clip.start), utc(clip.end)
    with open(os.path.join(con.out, "approve.json"), "w", encoding="utf-8") as f:
        json.dump(info, f, indent=2)
        f.write("\n")
    if "error" in info:
        return (EXIT_AFTER if clicked else EXIT_BEFORE), info
    return EXIT_OK, info


class _Named(cc._ClipScope):
    """A clip scope with a free-form name (the recorder's own scopes are keyed to the S17-S20 shot list)."""

    def __exit__(self, etype, exc, tb):
        import shutil
        try:
            start, end = self.clip.finish()
            self.clip.end = end
            cc.encode(self.clip.frames, start, end, os.path.join(self.console.out, self.name + ".mp4"))
        finally:
            shutil.rmtree(self.td, ignore_errors=True)
        return False


cc.Console.record_named = lambda self, name: _Named(self, name)


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--secrets", required=True)
    ap.add_argument("--token", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--lead", type=float, default=3.0)
    ap.add_argument("--hold", type=float, default=6.0)
    ap.add_argument("--headed", action="store_true")
    a = ap.parse_args(argv)
    s = json.load(open(a.secrets, encoding="utf-8"))
    out = os.path.join(a.out, "console")
    try:
        sup = Supervisor(s, out)
        sup.headless = not a.headed
        with sup as con:
            con.sign_in()
            rc, info = approve(con, a.token, a.lead, a.hold)
    except cc.CaptureError as e:
        print("FAIL " + str(e))
        return EXIT_BEFORE
    print(("PASS approved in the console" if rc == EXIT_OK else "FAIL " + info.get("error", "")) + f" (step-up {'asked' if info.get('stepUp') else 'not asked'})")
    return rc


if __name__ == "__main__":
    sys.exit(main())
