// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;
using System.Linq;
using System.Text.Json;
using DeviceChain.Demos.Hud;

namespace DeviceChain.Harborpulse.Model.Director
{
    /// <summary>
    /// A page's line chart as authored: whose readings of which metric, over which hours, against which level of the layout, and which
    /// recorded events are marked on it. It carries no reading of its own; <see cref="StoryChartReader"/> takes every point and mark
    /// from the platform's record.
    /// </summary>
    public sealed class StoryChart
    {
        public sealed class MarkSpec { public string Id, Label; public ChartMarkKind Kind; public Needs Needs; }
        public string Id { get; private set; }
        public string Title { get; private set; }
        public string Unit { get; private set; }
        public string Metric { get; private set; }
        public IReadOnlyList<string> Devices { get; private set; }
        /// <summary>The span of the chart, in sim hours, and its scale when no reading is outside it.</summary>
        public double FromSim { get; private set; }
        public double ToSim { get; private set; }
        public double Min { get; private set; }
        public double Max { get; private set; }
        public double? Limit { get; private set; }
        public string LimitLabel { get; private set; } = "";
        /// <summary>Sim minutes without a reading that make a gap.</summary>
        public double GapSimMin { get; private set; }
        public string GapLabel { get; private set; } = "";
        public IReadOnlyList<MarkSpec> Marks { get; private set; }

        public static string Value(double v) => v.ToString("0.0", CultureInfo.InvariantCulture);

        internal static StoryChart Read(JsonElement e, HarborLayout layout)
        {
            StrictJson.Keys(e, "id", "title", "unit", "metric", "devices", "fromSim", "toSim", "min", "max", "limit", "limitLabel", "gapSimMin", "gapLabel", "marks");
            var c = new StoryChart
            {
                Id = StrictJson.Str(e, "id"), Title = StrictJson.Str(e, "title"), Unit = StrictJson.Str(e, "unit"), Metric = StrictJson.Str(e, "metric"),
                Devices = StrictJson.Array(e, "devices").Select(v => v.GetString()).ToArray(), FromSim = StrictJson.Num(e, "fromSim"), ToSim = StrictJson.Num(e, "toSim"),
                Min = StrictJson.Num(e, "min"), Max = StrictJson.Num(e, "max"), GapSimMin = StrictJson.Num(e, "gapSimMin"), GapLabel = StrictJson.Str(e, "gapLabel", "")
            };
            if (c.Devices.Count < 1 || c.Devices.Count > LineChart.MaxSeries || c.Devices.Distinct().Count() != c.Devices.Count || c.Devices.Any(t => layout.Devices.All(d => d.Token != t))) throw new FormatException("chart devices " + c.Id);
            if (!(c.ToSim > c.FromSim) || !(c.Max > c.Min) || !(c.GapSimMin > 0)) throw new FormatException("chart span " + c.Id);
            var limitLabel = "";
            if (e.TryGetProperty("limit", out _))
            {
                // the level is the layout's, never a number typed here
                if (StrictJson.Str(e, "limit") != "wetWellHighM") throw new FormatException("unknown chart limit " + c.Id);
                c.Limit = layout.Levels.WetWellHighM; limitLabel = StrictJson.Str(e, "limitLabel");
                if (!limitLabel.Contains("{limit}")) throw new FormatException("chart limit label must show the limit " + c.Id);
                c.LimitLabel = limitLabel.Replace("{limit}", Value(c.Limit.Value)) + " " + c.Unit;
            }
            c.Marks = StrictJson.Array(e, "marks").Select(m =>
            {
                StrictJson.Keys(m, "id", "label", "kind", "needs");
                var kind = StrictJson.Str(m, "kind"); if (kind != "alarm" && kind != "action" && kind != "cleared") throw new FormatException("unknown chart mark kind " + kind);
                return new MarkSpec { Id = StrictJson.Str(m, "id"), Label = StrictJson.Str(m, "label"), Kind = kind == "alarm" ? ChartMarkKind.Alarm : kind == "action" ? ChartMarkKind.Action : ChartMarkKind.Cleared, Needs = Needs.Parse(m.GetProperty("needs")) };
            }).ToArray();
            if (c.Marks.Count > LineChart.MaxMarks || c.Marks.Select(m => m.Id).Distinct().Count() != c.Marks.Count) throw new FormatException("chart marks " + c.Id);
            foreach (var m in c.Marks) m.Needs.ResolveTimes(layout);
            foreach (var text in c.Marks.Select(m => m.Label).Concat(new[] { c.Title, limitLabel, c.GapLabel }))
                if (text.Any(char.IsDigit) || text.Length > Storyboard.MaxRowLabel) throw new FormatException("chart lint: a literal digit or a long label: " + text);
            return c;
        }
    }

    /// <summary>Reads a page's chart from the observations at one instant. A reading stands at the time it was taken, whenever it arrived.</summary>
    public sealed class StoryChartReader
    {
        LineChart last; string signature;

        /// <summary>The chart as the record held it at the context's instant; the same instance again while nothing on it has changed.</summary>
        public LineChart At(StoryChart c, ObservationStore store, EvidenceContext context, HarborLayout layout)
        {
            var series = new List<ChartSeries>(); var newest = (Observation)null;
            foreach (var token in c.Devices)
            {
                var rows = store.Query(context.Run, "measure", EvidenceSource.Platform, false, context.NowS, c.FromSim, c.ToSim, token, c.Metric).ToArray();
                foreach (var o in rows) if (newest == null || o.Sim > newest.Sim) newest = o;
                series.Add(new ChartSeries(token, HudModel.ViewerName(layout.Devices.First(d => d.Token == token), layout), rows.Select(o => new ChartPoint(o.Sim * 3600, Number(o))).ToArray()));
            }
            var marks = new List<ChartMark>();
            foreach (var m in c.Marks)
            {
                var found = m.Needs.Evaluate(store, context);
                if (found.Holds) marks.Add(new ChartMark(m.Id, m.Label, m.Kind, found.Records.Min(o => o.Sim) * 3600));
            }
            var now = context.NowSim.GetValueOrDefault() * 3600;
            var seen = c.Id + "|" + context.Run + "|" + string.Join(",", series.Select(s => s.Points.Count + "@" + s.Points.Select(p => p.AtS).DefaultIfEmpty(0).Max().ToString("R", CultureInfo.InvariantCulture))) + "|" + string.Join(",", marks.Select(m => m.Id));
            if (seen != signature)
            {
                signature = seen;
                last = new LineChart
                {
                    Id = c.Id, Title = c.Title, Reading = c.Devices.Count == 1 && newest != null ? StoryChart.Value(Number(newest)) + " " + c.Unit : "", FromS = c.FromSim * 3600, ToS = c.ToSim * 3600,
                    FromLabel = HudModel.Clock(c.FromSim), ToLabel = HudModel.Clock(c.ToSim), MinValue = c.Min, MaxValue = c.Max, Limit = c.Limit, LimitLabel = c.LimitLabel,
                    GapS = c.GapSimMin * 60, GapLabel = c.GapLabel, Series = series, Marks = marks, MarkRows = c.Marks.Count
                };
            }
            last.NowS = now;
            return last;
        }
        static double Number(Observation o) => double.Parse(o.Field("value"), NumberStyles.Float, CultureInfo.InvariantCulture);
    }
}
