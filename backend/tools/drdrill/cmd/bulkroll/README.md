<!-- Copyright The DeviceChain Authors -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Snapshot upgrade evidence

Run `bulkroll check-snapshot BUNDLE.json EXPECTED.json` to replay an offline
capture. Supply `EXPECTED.json` independently from the run manifest. It binds
the session, fixture, cluster, PostgreSQL major and release artifacts to the
released v1.18.0 baseline and the selected v2.0.0 candidate. The evidence
projections are defined in [snapshot.go](snapshot.go).

The bundle contains the frozen membership and seed device state, the main
operation's request transcript, the install and upgrade receipts, and the
ordered writer observations. The partial, drained, withdrawn and final
checkpoints each contain a consistent database projection. Record elapsed
milliseconds on the observer's monotonic clock and Unix microseconds on the
database clock. The drained checkpoint can follow its mixed inventory
observation by up to two seconds. The withdrawn checkpoint needs a mixed
inventory observation at or within two seconds after the read. The
`Transition` stamps cover inventory observations while the old writer
terminates. The first-progress witness records a separate consistent read of
a newly committed post.

Exit 0 means the 100,000-target recording passed all four judges. Exit 2 means
the input could not be read or a required observation was missing. Exit 3
prints the complete set of failed judges for an evaluable recording.

- `PARTIAL` checks baseline creation and start, the sealed approval and
  snapshot identity, and a handoff with 10,000 to 30,000 committed posts.
- `WITHDRAWAL` checks direct inactive responses from the retained baseline and
  candidate writers, a 12-second drain, and a further 30-second interval with
  no posting or permit movement while driver passes and settlement continue.
- `CONTINUATION` checks candidate-only activation, timely new progress without
  another control request, and closure of the original operation against every
  frozen member and its independent device effect.
- `PROVENANCE` checks the expected release pair, session, successful upgrade
  receipts and ordered, gap-bounded observations.

`snapshot_test.go` contains synthetic recordings and isolated negative
controls. Its file-based test replays a 100,000-target bundle through the same
verdict used by the command.

`bulkroll check-snapshot-roll BUNDLE.json EXPECTED.json` first qualifies the
clean bundle and then requires each planted variation to fail exactly its
designated judge.
