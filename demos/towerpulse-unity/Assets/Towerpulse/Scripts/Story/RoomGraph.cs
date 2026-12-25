// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;
using DeviceChain.Towerpulse.Plane;

namespace DeviceChain.Towerpulse.Story
{
    /// <summary>One temperature reading of a room: when it was measured and when the story layer could first show it, both on the model clock.</summary>
    public readonly struct RoomReading
    {
        public RoomReading(string device, double measuredS, double seenS, double value, FactSource source)
        {
            Device = device ?? ""; MeasuredS = measuredS; SeenS = seenS; Value = value; Source = source;
        }

        public string Device { get; }
        public double MeasuredS { get; }
        public double SeenS { get; }
        public double Value { get; }
        public FactSource Source { get; }
    }

    /// <summary>
    /// The readings the room's graph is drawn from. With a platform (live, or in a recording) they are what the PLATFORM reported back, never what the
    /// device sent; offline they are the scripted stand-in's and carry <see cref="FactSource.Preview"/>.
    /// </summary>
    public sealed class RoomReadings
    {
        readonly List<RoomReading> items = new List<RoomReading>();
        readonly HashSet<string> known = new HashSet<string>(StringComparer.Ordinal);
        public IReadOnlyList<RoomReading> Items => items;
        public int Version { get; private set; }

        public static string KeyOf(DateTimeOffset occurredAt) { return occurredAt.UtcTicks.ToString(CultureInfo.InvariantCulture); }

        /// <summary>Keeps a reading once. <paramref name="key"/> identifies the measurement (its event time): the observer reports a last-known value again on every poll.</summary>
        public void Add(RoomReading r, string key)
        {
            if (double.IsNaN(r.Value) || double.IsInfinity(r.Value) || double.IsNaN(r.MeasuredS) || !known.Add(r.Source + "|" + r.Device + "|" + key)) return;
            items.Add(r);
            Version++;
        }
    }

    public enum GraphMarkKind { Alarm, Action, Cleared }

    public readonly struct GraphMark
    {
        public GraphMark(string id, string label, GraphMarkKind kind, double atS) { Id = id; Label = label; Kind = kind; AtS = atS; }
        public string Id { get; }
        public string Label { get; }
        public GraphMarkKind Kind { get; }
        public double AtS { get; }
    }

    /// <summary>The room's graph as it is true at one instant: the readings, the comfort limit and what was done about it. No pixels.</summary>
    public sealed class RoomGraphView
    {
        public string Device = "", Title = "", Reading = "", FromLabel = "", ToLabel = "", LimitLabel = "";
        public double FromS, ToS;
        /// <summary>NaN when the platform's rule is not known: then no line is drawn rather than a guessed one.</summary>
        public double LimitC = double.NaN;
        public readonly List<RoomReading> Points = new List<RoomReading>();
        public readonly List<GraphMark> Marks = new List<GraphMark>();
    }

    public static class RoomGraph
    {
        public const string Title = "Meeting room temperature", PreviewSuffix = " (preview)", GapLabel = "No readings";
        public const string AlarmLabel = "Alarm: too warm", ActionLabel = "More cooling sent", ClearedLabel = "Comfortable again";
        /// <summary>
        /// The span across the graph, the step its ends move by (so the axis stands still while the line grows), and the least it keeps free after now:
        /// room for the words beside a mark that was only just made.
        /// </summary>
        public const double SpanS = 2400, StepS = 300, LeadS = 900;
        /// <summary>The values at the bottom and the top; the drawing widens them for a reading outside.</summary>
        public const double MinC = 23, MaxC = 27;
        /// <summary>This many readings missing in a row (a minute at the usual pace) is a gap, not a line.</summary>
        public const double GapReadings = 6;

        /// <summary>
        /// The graph at model time <paramref name="now"/>, or null while there is no reading to draw. Only facts and readings of <paramref name="source"/>
        /// count: a graph never mixes the platform's word with the stand-in's.
        /// </summary>
        public static RoomGraphView Compose(string device, RoomReadings readings, AlarmBoard alarms, CommandBoard commands, FactSource source, double limitC, double now)
        {
            if (string.IsNullOrEmpty(device) || readings == null) return null;
            double to = Math.Floor(now / StepS) * StepS + StepS + LeadS;
            var view = new RoomGraphView { Device = device, FromS = to - SpanS, ToS = to, LimitC = limitC, Title = Title + (source == FactSource.Preview ? PreviewSuffix : "") };
            foreach (var r in readings.Items)
                if (r.Device == device && r.Source == source && r.SeenS <= now + 1e-6 && r.MeasuredS <= now + 1e-6 && r.MeasuredS >= view.FromS) view.Points.Add(r);
            if (view.Points.Count == 0) return null;
            view.Points.Sort((a, b) => a.MeasuredS.CompareTo(b.MeasuredS));
            view.Reading = Celsius(view.Points[view.Points.Count - 1].Value, "0.0");
            view.FromLabel = StoryBinding.HourMinute(view.FromS);
            view.ToLabel = StoryBinding.HourMinute(view.ToS);
            if (!double.IsNaN(limitC)) view.LimitLabel = LimitText(limitC);

            AlarmFact alarm = null;
            if (alarms != null)
                foreach (var a in alarms.Facts)
                    if (a.Device == device && a.Key == ComfortRule.AlarmKey && a.Source == source && a.RaisedAtS <= now + 1e-6) alarm = a;
            if (alarm == null || alarm.RaisedAtS < view.FromS) return view;
            view.Marks.Add(new GraphMark("alarm", AlarmLabel, GraphMarkKind.Alarm, alarm.RaisedAtS));
            double sent = SentAt(device, commands, source, alarm.RaisedAtS, now);
            if (!double.IsNaN(sent)) view.Marks.Add(new GraphMark("sent", ActionLabel, GraphMarkKind.Action, sent));
            if (alarm.ClearedAtS <= now + 1e-6) view.Marks.Add(new GraphMark("cleared", ClearedLabel, GraphMarkKind.Cleared, alarm.ClearedAtS));
            return view;
        }

        /// <summary>When the first cooling command after the alarm was sent, or NaN.</summary>
        static double SentAt(string device, CommandBoard commands, FactSource source, double from, double now)
        {
            double first = double.NaN;
            if (commands == null) return first;
            foreach (var c in commands.Cards)
            {
                if (c.Device != device || c.Name != Wire.BoostCooling) continue;
                double at = double.NaN;
                if (source == FactSource.Platform) { if (c.PlatformSaid(FactSelector.Sent, out var said)) at = said; }
                else if (c.Has(CardStage.Delivered)) at = c.AtS(CardStage.Delivered);
                if (double.IsNaN(at) || at < from - 1e-6 || at > now + 1e-6) continue;
                if (double.IsNaN(first) || at < first) first = at;
            }
            return first;
        }

        public static string LimitText(double limitC) { return "Comfort limit " + Celsius(limitC, "0.#"); }
        static string Celsius(double v, string format) { return v.ToString(format, CultureInfo.InvariantCulture) + " °C"; }
    }

    /// <summary>
    /// The comfort limit, read from the rule the PLATFORM judges the room by: the live app asks for the published profile's rules and keeps the answer in
    /// the recording's header. It is never assumed: with no readable rule the limit is NaN and the graph has no limit line.
    /// </summary>
    public static class ComfortRule
    {
        public const string ProfileToken = "tp-vav-profile", RuleToken = "tp-rule-zone-hot", AlarmKey = "zone-hot";
        public const string Query = "query($t:[String!]!){deviceProfilesByToken(tokens:$t){token detectionRules{token definition}}}";

        /// <summary>The temperature above which the rule finds the room too warm, from the query's data object; NaN when the answer does not hold such a rule.</summary>
        public static double LimitC(string dataJson)
        {
            try
            {
                if (!(MiniJson.Parse(dataJson) is Dictionary<string, object> data) || !data.TryGetValue("deviceProfilesByToken", out var p) || !(p is List<object> profiles)) return double.NaN;
                foreach (var item in profiles)
                {
                    if (!(item is Dictionary<string, object> profile) || !profile.TryGetValue("detectionRules", out var r) || !(r is List<object> rules)) continue;
                    foreach (var entry in rules)
                    {
                        if (!(entry is Dictionary<string, object> rule) || !rule.TryGetValue("token", out var token) || !RuleToken.Equals(token)) continue;
                        if (!rule.TryGetValue("definition", out var d) || !(d is string text) || !(MiniJson.Parse(text) is Dictionary<string, object> doc)) return double.NaN;
                        bool above = doc.TryGetValue("op", out var op) && "gt".Equals(op) && doc.TryGetValue("metric", out var metric) && Wire.Temp.Equals(metric);
                        return above && doc.TryGetValue("threshold", out var limit) && limit is double c ? c : double.NaN;
                    }
                }
            }
            catch (MiniJson.ParseException) { }
            return double.NaN;
        }
    }
}
