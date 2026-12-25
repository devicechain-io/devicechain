// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Linq;

namespace DeviceChain.Demos.Hud
{
    /// <summary>One recorded reading: when it was MEASURED (on the demo's record clock) and its value.</summary>
    public readonly struct ChartPoint
    {
        public ChartPoint(double atS, double value) { AtS = atS; Value = value; }
        public double AtS { get; }
        public double Value { get; }
    }

    /// <summary>One line. Its points may come in any order; the label is only drawn when a chart has two lines.</summary>
    public sealed class ChartSeries
    {
        public ChartSeries(string id, string label, IReadOnlyList<ChartPoint> points) { Id = id; Label = label ?? ""; Points = points ?? Array.Empty<ChartPoint>(); }
        public string Id { get; }
        public string Label { get; }
        public IReadOnlyList<ChartPoint> Points { get; }
    }

    /// <summary>What an event mark says: an alarm was raised (amber), something was done about it (blue), it is over (green).</summary>
    public enum ChartMarkKind { Alarm, Action, Cleared }

    public sealed class ChartMark
    {
        public ChartMark(string id, string label, ChartMarkKind kind, double atS) { Id = id; Label = label ?? ""; Kind = kind; AtS = atS; }
        public string Id { get; }
        /// <summary>Written for a viewer: "Pump started".</summary>
        public string Label { get; }
        public ChartMarkKind Kind { get; }
        public double AtS { get; }
    }

    /// <summary>
    /// A small line chart as it is true NOW: the caller passes only the readings and events its record holds at this instant, and
    /// <see cref="LineChartState"/> remembers when each first appeared. All times are on one clock of the caller's, in seconds.
    /// Pass the same instance again while nothing but <see cref="NowS"/> has changed.
    /// </summary>
    public sealed class LineChart
    {
        public const int MaxSeries = 2, MaxMarks = 3;
        /// <summary>Which chart this is. A new id starts afresh: what it already holds is simply there, without a fade.</summary>
        public string Id { get; set; } = "";
        public string Title { get; set; } = "";
        /// <summary>The newest reading in words ("2.4 m"), at the right of the title; empty for none.</summary>
        public string Reading { get; set; } = "";
        /// <summary>The span of time across the chart, and what is written under its two ends ("17:05").</summary>
        public double FromS { get; set; }
        public double ToS { get; set; }
        public string FromLabel { get; set; } = "";
        public string ToLabel { get; set; } = "";
        /// <summary>The record's own instant: a line silent for longer than <see cref="GapS"/> before it has an open gap.</summary>
        public double NowS { get; set; }
        /// <summary>The values at the chart's bottom and top. They widen to hold a reading or a limit outside them; nothing is cut off.</summary>
        public double MinValue { get; set; }
        public double MaxValue { get; set; } = 1;
        /// <summary>The line the readings are judged against, or null, and its label ("Alarm level 2.5 m").</summary>
        public double? Limit { get; set; }
        public string LimitLabel { get; set; } = "";
        /// <summary>Two readings further apart than this are not joined: the space between them is a gap.</summary>
        public double GapS { get; set; } = double.PositiveInfinity;
        /// <summary>What a gap says while it is there ("No readings").</summary>
        public string GapLabel { get; set; } = "";
        public IReadOnlyList<ChartSeries> Series { get; set; } = Array.Empty<ChartSeries>();
        public IReadOnlyList<ChartMark> Marks { get; set; } = Array.Empty<ChartMark>();
        /// <summary>How many marks to keep room for, so the plot does not move when one appears.</summary>
        public int MarkRows { get; set; } = MaxMarks;
    }

    /// <summary>A piece of a line, in shares of the plot (0 .. 1 across and up).</summary>
    public struct ChartStroke
    {
        public int Series;
        public float X0, Y0, X1, Y1, Alpha;
        /// <summary>1 when a late reading has just filled in, falling to 0: drawn wider, so the eye finds what changed.</summary>
        public float Fresh;
    }
    public struct ChartDot { public int Series; public float X, Y, Alpha; }
    public struct ChartSpan { public float X0, X1; }
    public struct ChartMarkDraw { public ChartMark Mark; public float X, Alpha; }
    public sealed class ChartDraw
    {
        public readonly List<ChartStroke> Strokes = new List<ChartStroke>();
        /// <summary>Each line's newest reading, and any reading with a gap on both sides.</summary>
        public readonly List<ChartDot> Dots = new List<ChartDot>();
        /// <summary>Where at least one line has no readings, merged.</summary>
        public readonly List<ChartSpan> Gaps = new List<ChartSpan>();
        public readonly List<ChartMarkDraw> Marks = new List<ChartMarkDraw>();
        public float? LimitY;
    }

    /// <summary>
    /// The chart's timing and scaling. A new reading extends its line to the right (<see cref="ExtendS"/>). A reading that arrives after a
    /// later one is LATE: it fades in at its own time (<see cref="LateFadeS"/>), and the gap it lay in shrinks. No value is made up: a line
    /// only ever joins two readings of the record, and never across a gap.
    /// </summary>
    public sealed class LineChartState
    {
        public const double ExtendS = 0.4, LateFadeS = 0.6, FreshS = 1.8, MarkFadeS = 0.25, ExitFadeS = 0.6;

        sealed class Line
        {
            public List<ChartPoint> Points = new List<ChartPoint>();
            public readonly Dictionary<double, double> LateAtS = new Dictionary<double, double>();
            public double FrontFrom, FrontTo, FrontAtS = double.NegativeInfinity;
            public double Front(double nowS) => FrontFrom + (FrontTo - FrontFrom) * Clamp((nowS - FrontAtS) / ExtendS);
        }
        readonly Dictionary<string, Line> lines = new Dictionary<string, Line>(StringComparer.Ordinal);
        readonly Dictionary<string, double> marksAtS = new Dictionary<string, double>(StringComparer.Ordinal);
        double? exitAtS;
        double min, max;
        public LineChart Chart { get; private set; }

        static double Clamp(double v) => v < 0 ? 0 : v > 1 ? 1 : v;

        /// <summary>What is true at <paramref name="nowS"/> (the presentation clock every fade runs on), or null for no chart.</summary>
        public void Set(LineChart chart, double nowS, double? exitAtS = null)
        {
            this.exitAtS = exitAtS;
            if (ReferenceEquals(chart, Chart)) return;
            var first = chart == null || Chart == null || chart.Id != Chart.Id;
            if (first) { lines.Clear(); marksAtS.Clear(); }
            if (chart != null) { Check(chart); Take(chart, nowS, first); }
            Chart = chart;
        }
        static void Check(LineChart c)
        {
            if (!(c.ToS > c.FromS) || !(c.MaxValue > c.MinValue)) throw new ArgumentException("a chart needs a span of time and of values: " + c.Id);
            if (c.Series.Count > LineChart.MaxSeries) throw new ArgumentException("a chart has at most " + LineChart.MaxSeries + " lines: " + c.Id);
            if (c.Marks.Count > LineChart.MaxMarks) throw new ArgumentException("a chart has at most " + LineChart.MaxMarks + " marks: " + c.Id);
            if (c.Series.Any(s => s.Points.Any(p => double.IsNaN(p.Value) || double.IsInfinity(p.Value)))) throw new ArgumentException("a reading must be a number: " + c.Id);
        }
        void Take(LineChart chart, double nowS, bool first)
        {
            foreach (var gone in lines.Keys.Where(id => chart.Series.All(s => s.Id != id)).ToArray()) lines.Remove(gone);
            foreach (var series in chart.Series)
            {
                // one reading per instant, in the order they were measured
                var points = series.Points.Where(p => p.AtS >= chart.FromS && p.AtS <= chart.ToS).GroupBy(p => p.AtS).Select(g => g.Last()).OrderBy(p => p.AtS).ToList();
                var known = lines.TryGetValue(series.Id, out var line); if (!known) lines.Add(series.Id, line = new Line());
                var last = points.Count > 0 ? points[points.Count - 1].AtS : chart.FromS;
                if (first || !known || line.Points.Count == 0 || last < line.FrontTo)
                {
                    // there when the chart opened, or the record was wound back: simply there. A line that begins later is drawn in.
                    var begins = !first && line.Points.Count == 0 && points.Count > 0;
                    line.LateAtS.Clear(); line.FrontTo = last; line.FrontFrom = begins ? points[0].AtS : last; line.FrontAtS = begins ? nowS : double.NegativeInfinity;
                }
                else
                {
                    var before = new HashSet<double>(line.Points.Select(p => p.AtS));
                    foreach (var p in points) if (p.AtS < line.FrontTo && !before.Contains(p.AtS)) line.LateAtS[p.AtS] = nowS;
                    if (last > line.FrontTo) { line.FrontFrom = line.Front(nowS); line.FrontTo = last; line.FrontAtS = nowS; }
                }
                line.Points = points;
            }
            foreach (var gone in marksAtS.Keys.Where(id => chart.Marks.All(m => m.Id != id)).ToArray()) marksAtS.Remove(gone);
            foreach (var mark in chart.Marks) if (!marksAtS.ContainsKey(mark.Id)) marksAtS.Add(mark.Id, first ? double.NegativeInfinity : nowS);
            min = chart.MinValue; max = chart.MaxValue;
            foreach (var v in lines.Values.SelectMany(l => l.Points).Select(p => p.Value).Concat(chart.Limit.HasValue ? new[] { chart.Limit.Value } : Array.Empty<double>())) { min = Math.Min(min, v); max = Math.Max(max, v); }
        }

        /// <summary>0 .. 1: the whole chart, fading out from its exit instant.</summary>
        public float Alpha(double nowS) => Chart == null ? 0 : exitAtS.HasValue ? (float)Clamp(1 - (nowS - exitAtS.Value) / ExitFadeS) : 1;

        float X(double atS) => (float)Clamp((atS - Chart.FromS) / (Chart.ToS - Chart.FromS));
        float Y(double value) => (float)((value - min) / (max - min));

        public ChartDraw Draw(double nowS)
        {
            var draw = new ChartDraw(); if (Chart == null) return draw;
            var gaps = new List<ChartSpan>();
            for (var s = 0; s < Chart.Series.Count; s++)
            {
                var line = lines[Chart.Series[s].Id]; var points = line.Points; var front = line.Front(nowS);
                float LateAlpha(ChartPoint p) => line.LateAtS.TryGetValue(p.AtS, out var at) ? (float)Clamp((nowS - at) / LateFadeS) : 1;
                float Fresh(ChartPoint p) => line.LateAtS.TryGetValue(p.AtS, out var at) ? 1 - (float)Clamp((nowS - at) / FreshS) : 0;
                for (var i = 0; i < points.Count; i++)
                {
                    var p = points[i]; var newest = i == points.Count - 1;
                    var joinsLeft = i > 0 && p.AtS - points[i - 1].AtS <= Chart.GapS; var joinsRight = !newest && points[i + 1].AtS - p.AtS <= Chart.GapS;
                    if (i > 0 && !joinsLeft) gaps.Add(new ChartSpan { X0 = X(points[i - 1].AtS), X1 = X(p.AtS) });
                    if (joinsLeft && points[i - 1].AtS < front)
                    {
                        var a = points[i - 1]; var t = Clamp((front - a.AtS) / (p.AtS - a.AtS)); // the newest piece is drawn as far as the front has come
                        draw.Strokes.Add(new ChartStroke { Series = s, X0 = X(a.AtS), Y0 = Y(a.Value), X1 = X(a.AtS + t * (p.AtS - a.AtS)), Y1 = Y(a.Value + t * (p.Value - a.Value)), Alpha = Math.Min(LateAlpha(a), LateAlpha(p)), Fresh = Math.Max(Fresh(a), Fresh(p)) });
                    }
                    if ((newest || !joinsLeft && !joinsRight) && p.AtS <= front) draw.Dots.Add(new ChartDot { Series = s, X = X(p.AtS), Y = Y(p.Value), Alpha = LateAlpha(p) });
                }
                var now = Math.Min(Chart.NowS, Chart.ToS);
                if (points.Count > 0 && now - points[points.Count - 1].AtS > Chart.GapS) gaps.Add(new ChartSpan { X0 = X(points[points.Count - 1].AtS), X1 = X(now) });
            }
            foreach (var gap in gaps.OrderBy(g => g.X0))
            {
                var at = draw.Gaps.Count - 1;
                if (at >= 0 && gap.X0 <= draw.Gaps[at].X1) draw.Gaps[at] = new ChartSpan { X0 = draw.Gaps[at].X0, X1 = Math.Max(draw.Gaps[at].X1, gap.X1) };
                else draw.Gaps.Add(gap);
            }
            if (Chart.Limit.HasValue) draw.LimitY = Y(Chart.Limit.Value);
            foreach (var mark in Chart.Marks.Where(m => m.AtS >= Chart.FromS && m.AtS <= Chart.ToS).OrderBy(m => m.AtS))
                draw.Marks.Add(new ChartMarkDraw { Mark = mark, X = X(mark.AtS), Alpha = (float)Clamp((nowS - marksAtS[mark.Id]) / MarkFadeS) });
            return draw;
        }

        /// <summary>
        /// Where the words of each mark's label start, in pixels across a plot <paramref name="width"/> wide, <paramref name="offset"/> from
        /// the mark so its icon is never under them. Each label has a row of its own, the earliest event at the top. The words stand to the
        /// right of their mark, or to its left when the right has no room. Words too long for either side are kept inside the plot, with
        /// room for the icon before them (see <see cref="IconX"/>).
        /// </summary>
        public static float[] LabelLefts(IReadOnlyList<float> markX, IReadOnlyList<float> wordWidths, float width, float offset)
            => markX.Select((x, i) => x + offset + wordWidths[i] <= width ? x + offset : x - offset - wordWidths[i] >= 0 ? x - offset - wordWidths[i] : Math.Max(offset, width - wordWidths[i])).ToArray();

        /// <summary>Where a mark's icon stands: at the mark, or just before its words when they had to be laid over the mark.</summary>
        public static float IconX(float markX, float wordsLeft, float wordsWidth, float offset)
            => markX > wordsLeft - offset + 0.01f && markX < wordsLeft + wordsWidth + offset - 0.01f ? wordsLeft - offset : markX;
    }
}
