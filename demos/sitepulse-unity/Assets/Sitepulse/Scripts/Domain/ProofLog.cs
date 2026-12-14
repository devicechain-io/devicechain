// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;
using System.Text.RegularExpressions;
using DeviceChain.Demos.Platform;

namespace DeviceChain.Sitepulse.Domain
{
    /// <summary>Who says a proof row is so: the platform (what the observer was told), the device (its own timeline), or the presenter's hand.</summary>
    public enum ProofSource { Platform, Device, Presenter }

    /// <summary>One row of a machine's evidence chain: when it happened, who says so, and the plain words.</summary>
    public readonly struct ProofRow
    {
        public ProofRow(DateTimeOffset at, ProofSource source, string text, bool seen = false, string display = null)
        {
            At = at;
            Source = source;
            Text = text;
            Seen = seen;
            this.display = display;
        }

        readonly string display;

        public DateTimeOffset At { get; }
        public ProofSource Source { get; }

        /// <summary>The row as the evidence says it, in the platform's and the machine's own terms (keys, states, tokens): what tests and logs read.</summary>
        public string Text { get; }

        /// <summary>The same row in a viewer's words (<see cref="ProofWords"/>): what the drawer prints. It says nothing <see cref="Text"/> does not.</summary>
        public string Display => display ?? Text;

        /// <summary>
        /// The time is when THIS APP saw the state (the 1 Hz poll), not when it happened: the platform does not date the transitions of a
        /// command between queued and finished. A drawer prints it as "seen hh:mm:ss", never as the time of the event.
        /// </summary>
        public bool Seen { get; }

        /// <summary>The label a drawer prints beside the row.</summary>
        public string SourceLabel => Source == ProofSource.Platform ? "DeviceChain" : Source == ProofSource.Device ? "machine" : "presenter";
    }

    /// <summary>Where a drawer reads its rows from; <see cref="Version"/> moves whenever a row is added or the log is cleared.</summary>
    public interface IProofRows
    {
        int Version { get; }

        /// <summary>Adds the newest <paramref name="max"/> rows of a device, oldest first, to <paramref name="into"/>.</summary>
        void Rows(string deviceId, List<ProofRow> into, int max);
    }

    /// <summary>The lines the platform's detection rules draw (sitepulse.go), which a proof row names when a sample crosses one.</summary>
    public static class RuleLines
    {
        public const double LowFuelPct = 15.0;
        public const double TyreLowKpa = 600.0;

        /// <summary>The line a measurement is watched against (the rule fires on a value BELOW it); false for a key no rule watches.</summary>
        public static bool TryBelow(string key, out double line)
        {
            switch (key)
            {
                case MeasurementKeys.FuelPct: line = LowFuelPct; return true;
                case MeasurementKeys.TyrePressureKpa: line = TyreLowKpa; return true;
                default: line = 0; return false;
            }
        }
    }

    /// <summary>
    /// The proof drawer's evidence, per device: only things that HAPPENED, each with the time it happened and who says so. A row is added
    /// when the platform said something (a sample on the far side of a rule's line, an alarm changing state, a command changing state),
    /// when the device's own timeline said something, or when the presenter's hand moved an input. Nothing is inferred: a command state
    /// the observer never saw has no row (except QUEUED, which the platform itself dated: see <see cref="CommandObserved"/>), an alarm that was never reported cleared has no CLEARED row, and a device's "SUCCESS" is never
    /// turned into a platform's SUCCESSFUL. A snapshot's measurement is a fact about the past, not an event, and adds no row. Main thread.
    /// </summary>
    public sealed class ProofLog : IProofRows
    {
        public const int MaxPerDevice = 80;
        const int MaxText = 84;

        /// <summary>The device timeline's kinds the drawer shows. The rest (driving back to its track, back at work, queue arrivals) are the machine's own business.</summary>
        static readonly HashSet<string> ShownKinds = new HashSet<string>(StringComparer.Ordinal)
        {
            "received", "accepted", "refused", "superseded", "refuelling", "outcome", "stalled", "presenter",
        };

        // where a row of one command's chain stands, whatever clock each row was dated by: queued, sent, anything else short of
        // finished, the device receiving it, the device accepting (or refusing, or being superseded), the device's outcome, the platform's
        // finishing state. The order of ONE command's rows is this, never a comparison of their times.
        const int StageNone = 0, StageQueued = 10, StageSent = 20, StageOther = 25, StageReceived = 30, StageAnswered = 40, StageOutcome = 50, StageTerminal = 60;

        sealed class Entry
        {
            public ProofRow Row;
            public long Seq;
            public int Stage;

            /// <summary>A platform command row: the command's token and when the platform queued it.</summary>
            public string CommandToken;
            public DateTimeOffset Queued;

            /// <summary>A device row about a command: the tail of the command token the machine printed (null when its text had none).</summary>
            public string Tail;
            public string Kind;

            // computed on every rebuild
            public string Group;
            public DateTimeOffset Pos;
        }

        sealed class Lane
        {
            public readonly List<Entry> Entries = new List<Entry>();
            public readonly HashSet<string> Seen = new HashSet<string>(StringComparer.Ordinal);
            public readonly Dictionary<string, bool> Armed = new Dictionary<string, bool>(StringComparer.Ordinal);
            public readonly Dictionary<string, (string state, DateTimeOffset at)> AlarmLast = new Dictionary<string, (string, DateTimeOffset)>(StringComparer.Ordinal);
            public readonly List<Entry> Sorted = new List<Entry>();
            public long NextSeq;
        }

        readonly Dictionary<string, Lane> lanes = new Dictionary<string, Lane>(StringComparer.Ordinal);

        public int Version { get; private set; }

        public void Reset()
        {
            lanes.Clear();
            Version++;
        }

        Lane Of(string device)
        {
            if (!lanes.TryGetValue(device, out var l)) lanes[device] = l = new Lane();
            return l;
        }

        static string Num(double v, string format = "0.##") => v.ToString(format, CultureInfo.InvariantCulture);

        static string Clip(string s) => s.Length <= MaxText ? s : s.Substring(0, MaxText - 1) + "…";

        void Add(Lane lane, Entry e)
        {
            e.Seq = lane.NextSeq++;
            lane.Entries.Add(e);
            if (lane.Entries.Count > MaxPerDevice)
            {
                // the oldest row makes room; the presenter's hand is the one thing never evicted
                Rebuild(lane);
                Entry drop = null;
                foreach (var x in lane.Sorted)
                    if (x.Row.Source != ProofSource.Presenter) { drop = x; break; }
                lane.Entries.Remove(drop ?? lane.Sorted[0]);
            }

            Rebuild(lane);
            Version++;
        }

        static Entry Plain(DateTimeOffset at, ProofSource source, string text, string display) => new Entry { Row = new ProofRow(at, source, text, false, display), Stage = StageNone };

        /// <summary>The tail of a command token a machine's "received" text carries: "goto-refuel (…abc)" is "abc".</summary>
        static string TailOf(string text)
        {
            if (string.IsNullOrEmpty(text) || text[text.Length - 1] != ')') return null;
            var open = text.LastIndexOf('(');
            if (open < 0) return null;
            var tail = text.Substring(open + 1, text.Length - open - 2).TrimStart('…');
            return tail.Length >= 3 ? tail : null;
        }

        /// <summary>
        /// Puts a lane's rows in order. Rows of no command go by the time they happened. The rows of ONE command stay together and in causal
        /// order (<see cref="StageQueued"/> to <see cref="StageTerminal"/>): the handshake (queued, sent, received, accepted) stands where the
        /// command was queued, and the finish (the device's outcome, then the platform's finishing state) where the device says it finished.
        /// A time seen by a poll, or taken from the device's clock, is only ever a clamp: a row cannot stand above its own command's queueing.
        /// </summary>
        static void Rebuild(Lane lane)
        {
            var anchors = new Dictionary<string, DateTimeOffset>(StringComparer.Ordinal);
            foreach (var e in lane.Entries)
                if (e.CommandToken != null && !anchors.ContainsKey(e.CommandToken)) anchors[e.CommandToken] = e.Queued;

            // which command a device row is about: a "received" names it by its token's tail, and what the machine says next is about the same one
            string current = null;
            foreach (var e in lane.Entries)
            {
                if (e.Kind == null) continue;
                var tail = e.Kind == "received" ? e.Tail : (e.Tail ?? current);
                if (e.Kind == "received") current = tail;
                if (e.Stage == StageNone || tail == null) { e.Group = null; continue; }
                string found = null;
                foreach (var t in anchors.Keys)
                    if (t.EndsWith(tail, StringComparison.Ordinal) && (found == null || anchors[t] > anchors[found])) found = t;
                e.Group = found;
            }

            var outcomeAt = new Dictionary<string, DateTimeOffset>(StringComparer.Ordinal);
            foreach (var e in lane.Entries)
                if (e.Kind != null && e.Group != null && e.Stage == StageOutcome)
                {
                    var p = e.Row.At > anchors[e.Group] ? e.Row.At : anchors[e.Group];
                    if (!outcomeAt.TryGetValue(e.Group, out var held) || p > held) outcomeAt[e.Group] = p;
                }

            foreach (var e in lane.Entries)
            {
                if (e.CommandToken != null) e.Group = e.CommandToken;
                if (e.Group == null) { e.Pos = e.Row.At; continue; }
                var anchor = anchors[e.Group];
                if (e.Stage == StageOutcome) e.Pos = e.Row.At > anchor ? e.Row.At : anchor;
                else if (e.Stage == StageTerminal) e.Pos = outcomeAt.TryGetValue(e.Group, out var o) ? o : (e.Row.At > anchor ? e.Row.At : anchor);
                else e.Pos = anchor;
            }

            lane.Sorted.Clear();
            lane.Sorted.AddRange(lane.Entries);
            lane.Sorted.Sort((a, b) =>
            {
                var c = a.Pos.UtcTicks.CompareTo(b.Pos.UtcTicks);
                if (c != 0) return c;
                c = a.Stage.CompareTo(b.Stage);
                return c != 0 ? c : a.Seq.CompareTo(b.Seq);
            });
        }

        /// <summary>
        /// A measurement the platform reported. Its first sample below a rule's line (after one at or above it) is a row; a snapshot's
        /// value is not an event and adds nothing, and does not re-arm the line.
        /// </summary>
        public void SampleObserved(string device, string key, double value, DateTimeOffset occurredAt, bool fromSnapshot)
        {
            if (device == null || fromSnapshot || !RuleLines.TryBelow(key, out var line)) return;
            var lane = Of(device);
            var armed = !lane.Armed.TryGetValue(key, out var a) || a;
            if (value >= line)
            {
                lane.Armed[key] = true;
                return;
            }

            if (!armed) return;
            lane.Armed[key] = false;
            var unit = MeasurementKeys.Unit(key);
            Add(lane, Plain(occurredAt, ProofSource.Platform, $"sample {key} {Num(value, "0.0#")} {unit} — below the rule line ({Num(line)} {unit})", ProofWords.Sample(key, value, line)));
        }

        /// <summary>
        /// An alarm event the platform reported. The platform keeps ONE alarm row per device and key and flips it between ACTIVE and CLEARED
        /// in place, so its token is the same every cycle: a row is one TRANSITION (a state, at the time it happened), however often the same
        /// transition is told (the startup snapshot, then the stream). A repeat of the state it is already in (an acknowledgement, a new
        /// severity) is not a new transition.
        /// </summary>
        public void AlarmObserved(string device, string token, string key, string state, string severity, DateTimeOffset occurredAt)
        {
            if (device == null || token == null || key == null || state == null) return;
            var lane = Of(device);
            if (!lane.Seen.Add("a|" + token + "|" + state + "|" + occurredAt.UtcTicks.ToString(CultureInfo.InvariantCulture))) return;
            // a state it is already in, as of a time no earlier than the last one, is the same transition told again (or an acknowledgement)
            if (lane.AlarmLast.TryGetValue(token, out var last))
            {
                if (occurredAt >= last.at)
                {
                    if (last.state == state) return;
                    lane.AlarmLast[token] = (state, occurredAt);
                }
            }
            else lane.AlarmLast[token] = (state, occurredAt);

            Add(lane, Plain(occurredAt, ProofSource.Platform, "alarm " + key + " " + state + (string.IsNullOrEmpty(severity) ? "" : " · " + severity), ProofWords.Alarm(key, state, severity)));
        }

        /// <summary>
        /// A command's state as the observer last saw it: one row for each state of each command it SAW. QUEUED is dated when the platform
        /// queued it; every other state is dated when this app SAW it (the platform does not date the transitions between), and says so
        /// (<see cref="ProofRow.Seen"/>). The rows of one command are ordered causally, not by those times.
        ///
        /// The platform's own <c>queued</c> time is a recorded fact about every command, so a command first seen already SENT (or finished)
        /// still gets its QUEUED row, dated by that time and sourced to the platform, never "seen". When the platform gave no queued time
        /// (<paramref name="queuedAt"/> null) there is nothing to date it by and no row is made up.
        /// </summary>
        public void CommandObserved(string device, string token, string name, string status, DateTimeOffset? queuedAt, DateTimeOffset observedAt)
        {
            if (device == null || token == null || name == null || status == null) return;
            var lane = Of(device);
            var anchor = queuedAt ?? observedAt;
            var queuedKey = "c|" + token + "|QUEUED";
            if (status == "QUEUED")
            {
                if (!lane.Seen.Add(queuedKey)) return;
                Add(lane, new Entry { Row = new ProofRow(anchor, ProofSource.Platform, "command " + name + " QUEUED", !queuedAt.HasValue, ProofWords.Command(name, "QUEUED")), Stage = StageQueued, CommandToken = token, Queued = anchor });
                return;
            }

            // first seen already past QUEUED: the platform still recorded when it queued the command
            if (queuedAt.HasValue && lane.Seen.Add(queuedKey))
                Add(lane, new Entry { Row = new ProofRow(anchor, ProofSource.Platform, "command " + name + " QUEUED", false, ProofWords.Command(name, "QUEUED")), Stage = StageQueued, CommandToken = token, Queued = anchor });

            if (!lane.Seen.Add("c|" + token + "|" + status)) return;
            var stage = status == "SENT" ? StageSent : CommandStatus.Parse(status).IsTerminal ? StageTerminal : StageOther;
            Add(lane, new Entry { Row = new ProofRow(observedAt, ProofSource.Platform, "command " + name + " " + status, true, ProofWords.Command(name, status)), Stage = stage, CommandToken = token, Queued = anchor });
        }

        /// <summary>A row of the machine's own timeline (its account of what it did). Kinds the drawer does not show are ignored.</summary>
        public void DeviceRow(string device, DateTimeOffset at, string kind, string text)
        {
            if (device == null || kind == null || !ShownKinds.Contains(kind)) return;
            var source = kind == "presenter" ? ProofSource.Presenter : ProofSource.Device;
            var stage = kind == "received" ? StageReceived
                : kind == "accepted" || kind == "refused" || kind == "superseded" ? StageAnswered
                : kind == "outcome" ? StageOutcome : StageNone;
            var e = Plain(at, source, Clip(kind + " · " + (text ?? "")), Clip(ProofWords.Device(kind, text ?? "")));
            e.Kind = kind;
            e.Stage = stage;
            e.Tail = kind == "received" ? TailOf(text) : null;
            Add(Of(device), e);
        }

        /// <summary>
        /// The newest <paramref name="max"/> rows, oldest first. The presenter's rows are pinned: when the chain is longer than the drawer
        /// the other rows give way, never the disclosure that the presenter's hand moved an input.
        /// </summary>
        public void Rows(string deviceId, List<ProofRow> into, int max)
        {
            if (deviceId == null || !lanes.TryGetValue(deviceId, out var lane)) return;
            var all = lane.Sorted;
            if (all.Count <= max)
            {
                foreach (var e in all) into.Add(e.Row);
                return;
            }

            var keep = new bool[all.Count];
            var budget = max;
            for (var i = all.Count - 1; i >= 0 && budget > 0; i--)
                if (all[i].Row.Source == ProofSource.Presenter) { keep[i] = true; budget--; }
            for (var i = all.Count - 1; i >= 0 && budget > 0; i--)
                if (!keep[i]) { keep[i] = true; budget--; }
            for (var i = 0; i < all.Count; i++)
                if (keep[i]) into.Add(all[i].Row);
        }
    }

    /// <summary>
    /// The drawer's rows in a viewer's words. Each says what its evidence says and no more: a command the platform SENT is "sent", never
    /// "received"; the machine's SUCCESS is "done" and the platform's SUCCESSFUL is "complete", each beside its own source; a reading below
    /// a line keeps one decimal rounded down, so it never prints as the line. A machine's words this does not recognise are shown as the
    /// machine said them.
    /// </summary>
    public static class ProofWords
    {
        static string Num(double v, string format) => v.ToString(format, CultureInfo.InvariantCulture);

        /// <summary>One decimal, rounded down: 14.96 is 14.9, never 15.0.</summary>
        static string Down1(double v) => Num(Math.Floor(v * 10.0 + 1e-9) / 10.0, "0.0");

        static bool Known(IReadOnlyList<string> list, string key)
        {
            foreach (var k in list)
                if (k == key) return true;
            return false;
        }

        public static string Sample(string key, double value, double line)
        {
            var unit = MeasurementKeys.Unit(key);
            return $"{MeasurementKeys.Label(key)} {Down1(value)} {unit}, below {Num(line, "0.##")} {unit}";
        }

        public static string Alarm(string key, string state, string severity)
        {
            var what = Known(AlarmKeys.All, key) ? AlarmKeys.Label(key) : key;
            var change = state == "ACTIVE" ? "raised" : state == "CLEARED" ? "cleared" : state.ToLowerInvariant();
            return what + " alarm " + change + (string.IsNullOrEmpty(severity) ? "" : " · " + Capital(severity));
        }

        static string Capital(string s) => s.Length > 1 && s.ToUpperInvariant() == s ? s.Substring(0, 1) + s.Substring(1).ToLowerInvariant() : s;

        /// <summary>What a command asks for: "Refuel", "Move" (to an area), or its key.</summary>
        static string Task(string name) => name == CommandKeys.GotoRefuel ? "Refuel" : name == CommandKeys.GotoArea ? "Move" : name;

        public static string Command(string name, string status)
        {
            var task = Task(name);
            switch (status)
            {
                case "QUEUED": return task + " requested";
                case "HELD": return task + " request on hold";
                case "SENT": return task + " request sent";
                case "PARKED": return task + " request awaiting delivery";
                case "SUCCESSFUL": return task + " complete";
                case "FAILED": return task + " failed";
                case "TIMEOUT": return task + " timed out";
                case "EXPIRED": return task + " request expired";
                case "CANCELLED": return task + " cancelled";
                default: return task + " " + status;
            }
        }

        /// <summary>An area token as a place: the three Sitepulse areas by name, any other as itself.</summary>
        static string Place(string area) => area switch
        {
            "sp-zone-yard" => "the equipment yard",
            "sp-zone-cut" => "the excavation face",
            "sp-zone-fill" => "the fill area",
            "refuel bay" => "the fuel bay",
            _ => area,
        };

        static readonly Regex Received = new Regex(@"^(\S+)(?: (\S+))? \(…?[^)]*\)$");
        static readonly Regex Route = new Regex(@"^(.+): route (\d+) m, ETA (\d+) s$");
        static readonly Regex ServiceAt = new Regex(@"^service (started|stopped) at ([0-9.]+)% fuel$");
        static readonly Regex ServiceFinished = new Regex(@"^service finished: ([0-9.]+)% -> ([0-9.]+)%$");
        static readonly Regex Refuelled = new Regex(@"^refuelled ([0-9.]+)% to ([0-9.]+)%$");
        static readonly Regex LowFuelPrepared = new Regex(@"^prepare low-fuel cycle: fuel ([0-9.]+)% -> ([0-9.]+)%");
        static readonly Regex LeakStarted = new Regex(@"^puncture \(a slow tyre leak\): tyre pressure ([0-9.]+) -> ([0-9.]+) kPa");

        /// <summary>A row of the machine's own timeline, by its kind and text as the machine wrote them.</summary>
        public static string Device(string kind, string text)
        {
            Match m;
            switch (kind)
            {
                case "received":
                    m = Received.Match(text);
                    if (!m.Success) break;
                    if (m.Groups[1].Value == CommandKeys.GotoRefuel) return "Refuel request received";
                    if (m.Groups[1].Value == CommandKeys.GotoArea && m.Groups[2].Success) return "Request received: go to " + Place(m.Groups[2].Value);
                    return "Request received: " + m.Groups[1].Value;
                case "accepted":
                    m = Route.Match(text);
                    if (m.Success) return $"Heading to {Place(m.Groups[1].Value)}, {m.Groups[2].Value} m, about {m.Groups[3].Value} s";
                    return "Heading to " + Place(text);
                case "refused":
                    return "Refused: " + text;
                case "superseded":
                    return "Replaced by a newer request";
                case "refuelling":
                    m = ServiceAt.Match(text);
                    if (m.Success) return $"Refuelling {m.Groups[1].Value} at {m.Groups[2].Value}%";
                    m = ServiceFinished.Match(text);
                    if (m.Success) return $"Refuelling finished, {m.Groups[1].Value}% to {m.Groups[2].Value}%";
                    if (text == "service started") return "Refuelling started";
                    break;
                case "outcome":
                    if (text == "SUCCESS") return "Done";
                    if (text.StartsWith("SUCCESS: ", StringComparison.Ordinal))
                    {
                        var note = text.Substring(9);
                        m = Refuelled.Match(note);
                        return m.Success ? $"Done: refuelled from {m.Groups[1].Value}% to {m.Groups[2].Value}%" : "Done: " + note;
                    }

                    if (text.StartsWith("FAILED: ", StringComparison.Ordinal)) return "Could not finish: " + text.Substring(8);
                    if (text.StartsWith("DROPPED: ", StringComparison.Ordinal)) return "Dropped: " + text.Substring(9);
                    break;
                case "stalled":
                    if (text == "out of fuel: stopped where it stood") return "Out of fuel, stopped";
                    break;
                case "presenter":
                    m = LowFuelPrepared.Match(text);
                    if (m.Success) return $"Demo: fuel set from {m.Groups[1].Value}% to {m.Groups[2].Value}%";
                    m = LeakStarted.Match(text);
                    if (m.Success) return $"Demo: slow tyre leak, {m.Groups[1].Value} to {m.Groups[2].Value} kPa";
                    return "Demo: " + text;
            }

            return kind + " · " + text;
        }
    }
}
