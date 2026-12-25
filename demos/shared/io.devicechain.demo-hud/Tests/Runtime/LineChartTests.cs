// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Linq;
using NUnit.Framework;

namespace DeviceChain.Demos.Hud.Tests
{
    public class LineChartTests
    {
        static ChartPoint[] At(params double[] times) => times.Select(t => new ChartPoint(t, t / 10)).ToArray();
        static LineChart Chart(ChartPoint[] points, double now = 100, ChartMark[] marks = null, ChartPoint[] second = null) => new LineChart
        {
            Id = "c", FromS = 0, ToS = 100, NowS = now, MinValue = 0, MaxValue = 10, GapS = 10, Marks = marks ?? new ChartMark[0],
            Series = second == null ? new[] { new ChartSeries("a", "A", points) } : new[] { new ChartSeries("a", "A", points), new ChartSeries("b", "B", second) }
        };
        static ChartDraw Draw(LineChart chart) { var s = new LineChartState(); s.Set(chart, 0); return s.Draw(0); }

        [Test]
        public void AReadingStandsAtItsOwnTimeAndValue()
        {
            var d = Draw(Chart(At(20, 30), 30)); var s = d.Strokes.Single();
            Assert.That(new[] { s.X0, s.Y0, s.X1, s.Y1, s.Alpha }, Is.EqualTo(new[] { 0.2f, 0.2f, 0.3f, 0.3f, 1f }).Within(1e-5));
            var dot = d.Dots.Single(); Assert.That(new[] { dot.X, dot.Y }, Is.EqualTo(new[] { 0.3f, 0.3f }).Within(1e-5), "the newest reading");
            Assert.That(Draw(Chart(At(-5, 20, 30, 105))).Strokes, Has.Count.EqualTo(1), "a reading outside the time span is not drawn");
        }

        [Test]
        public void TheScaleWidensToHoldEveryReadingAndTheLimit()
        {
            var chart = Chart(new[] { new ChartPoint(10, -10), new ChartPoint(20, 5) }, 20); chart.Limit = 30;
            var d = Draw(chart); Assert.That(d.LimitY, Is.EqualTo(1).Within(1e-5)); Assert.That(d.Strokes[0].Y0, Is.EqualTo(0).Within(1e-5)); Assert.That(d.Strokes[0].Y1, Is.EqualTo(0.375f).Within(1e-5));
            chart = Chart(At(10, 20), 20); chart.Limit = 5; Assert.That(Draw(chart).LimitY, Is.EqualTo(0.5f).Within(1e-5), "the caller's scale stands when everything fits");
        }

        [Test]
        public void ALineIsNeverDrawnAcrossAGap()
        {
            var d = Draw(Chart(At(0, 10, 50, 60), 60));
            Assert.That(d.Strokes.Select(s => s.X1), Is.EqualTo(new[] { 0.1f, 0.6f }).Within(1e-5));
            Assert.That(d.Gaps, Has.Count.EqualTo(1)); Assert.That(new[] { d.Gaps[0].X0, d.Gaps[0].X1 }, Is.EqualTo(new[] { 0.1f, 0.5f }).Within(1e-5));
            // a line gone quiet has an open gap up to now, which starts only after the gap's own length
            Assert.That(Draw(Chart(At(0, 10), 20)).Gaps, Is.Empty);
            var open = Draw(Chart(At(0, 10), 45)).Gaps.Single(); Assert.That(new[] { open.X0, open.X1 }, Is.EqualTo(new[] { 0.1f, 0.45f }).Within(1e-5));
            // a reading alone between two gaps is still seen
            Assert.That(Draw(Chart(At(0, 10, 40, 80, 90), 90)).Dots.Select(p => p.X), Is.EqualTo(new[] { 0.4f, 0.9f }).Within(1e-5));
        }

        [Test]
        public void TwoLinesMissingAtOnceAreOneGap()
        {
            var d = Draw(Chart(At(0, 10, 50, 60), 60, null, At(0, 10, 20, 60)));
            var g = d.Gaps.Single(); Assert.That(new[] { g.X0, g.X1 }, Is.EqualTo(new[] { 0.1f, 0.6f }).Within(1e-5));
        }

        [Test]
        public void ANewReadingExtendsTheLineToTheRight()
        {
            var state = new LineChartState(); state.Set(Chart(At(0, 10), 10), 5); Assert.That(state.Draw(5).Strokes.Single().X1, Is.EqualTo(0.1f).Within(1e-5), "what the chart opened with is simply there");
            state.Set(Chart(At(0, 10, 20), 20), 6);
            Assert.That(state.Draw(6).Strokes, Has.Count.EqualTo(1));
            Assert.That(state.Draw(6 + LineChartState.ExtendS / 2).Strokes[1].X1, Is.EqualTo(0.15f).Within(1e-4));
            Assert.That(state.Draw(7).Strokes[1].X1, Is.EqualTo(0.2f).Within(1e-5)); Assert.That(state.Draw(7).Strokes.All(s => s.Fresh == 0 && s.Alpha == 1), Is.True);
        }

        [Test]
        public void ALateReadingFillsInAtItsOwnTimeAndTheGapShrinks()
        {
            var state = new LineChartState(); state.Set(Chart(At(0, 10, 50, 60), 60), 0);
            state.Set(Chart(At(0, 10, 18, 26, 50, 60), 60), 10);
            var d = state.Draw(10); Assert.That(d.Gaps.Single().X0, Is.EqualTo(0.26f).Within(1e-5)); Assert.That(d.Gaps.Single().X1, Is.EqualTo(0.5f).Within(1e-5));
            Assert.That(d.Strokes.Where(s => s.X0 >= 0.09f && s.X1 < 0.27f).Select(s => s.Alpha), Is.EqualTo(new[] { 0f, 0f })); Assert.That(d.Strokes.Last().Alpha, Is.EqualTo(1), "the line after the gap does not flicker");
            d = state.Draw(10 + LineChartState.LateFadeS); Assert.That(d.Strokes[1].Alpha, Is.EqualTo(1).Within(1e-4)); Assert.That(d.Strokes[1].Fresh, Is.InRange(0.1f, 0.9f));
            Assert.That(state.Draw(13).Strokes.All(s => s.Fresh == 0), Is.True);
            state.Set(Chart(At(0, 10, 18, 26, 34, 42, 50, 60), 60), 14); d = state.Draw(20); Assert.That(d.Gaps, Is.Empty); Assert.That(d.Strokes, Has.Count.EqualTo(7));
        }

        [Test]
        public void ReadingsMayComeInAnyOrderAndTheSameOneTwice()
        {
            var d = Draw(Chart(At(20, 0, 10, 10), 20)); Assert.That(d.Strokes.Select(s => s.X0), Is.EqualTo(new[] { 0f, 0.1f }).Within(1e-5));
        }

        [Test]
        public void ARecordWoundBackIsDrawnAsItStoodThen()
        {
            var state = new LineChartState(); state.Set(Chart(At(0, 10, 20, 30), 30), 5); state.Set(Chart(At(0, 10), 10), 6);
            Assert.That(state.Draw(6).Strokes.Single().X1, Is.EqualTo(0.1f).Within(1e-5));
        }

        [Test]
        public void AMarkFadesInWhenItsEventIsRecordedAndTheChartLeavesAtItsExit()
        {
            var alarm = new ChartMark("alarm", "Alarm raised", ChartMarkKind.Alarm, 40); var clear = new ChartMark("clear", "Back to normal", ChartMarkKind.Cleared, 60);
            var state = new LineChartState(); state.Set(Chart(At(40), 40, new[] { alarm }), 0); Assert.That(state.Draw(0).Marks.Single().Alpha, Is.EqualTo(1));
            state.Set(Chart(At(40), 60, new[] { clear, alarm }), 3, 8); var d = state.Draw(3);
            Assert.That(d.Marks.Select(m => m.Mark.Id), Is.EqualTo(new[] { "alarm", "clear" }), "in the order they happened"); Assert.That(d.Marks.Select(m => m.Alpha), Is.EqualTo(new[] { 1f, 0f }));
            Assert.That(d.Marks[1].X, Is.EqualTo(0.6f).Within(1e-5));
            Assert.That(state.Alpha(8), Is.EqualTo(1)); Assert.That(state.Alpha(8.3), Is.EqualTo(0.5f).Within(1e-4)); Assert.That(state.Alpha(9), Is.EqualTo(0));
            state.Set(null, 10); Assert.That(state.Alpha(10), Is.EqualTo(0)); Assert.That(state.Draw(10).Strokes, Is.Empty);
        }

        [Test]
        public void MarkLabelsStayInsideThePlotAndClearOfTheirIcons()
        {
            float[] marks = { 100, 380, 200, 0, 400 }, words = { 120, 120, 330, 120, 120 };
            var lefts = LineChartState.LabelLefts(marks, words, 400, 13);
            Assert.That(lefts, Is.EqualTo(new[] { 113f, 247f, 70f, 13f, 267f }), "right of the mark; left of it when the right is full; inside the plot when neither side has room");
            for (var i = 0; i < marks.Length; i++)
            {
                var icon = LineChartState.IconX(marks[i], lefts[i], words[i], 13);
                Assert.That(icon, Is.EqualTo(i == 2 ? 57 : marks[i])); Assert.That(icon + 7 <= lefts[i] || icon - 7 >= lefts[i] + words[i], Is.True, "no icon on the words of label " + i);
            }
        }

        [Test]
        public void AChartThatCannotBeDrawnIsRefused()
        {
            void Refused(Action<LineChart> spoil) { var c = Chart(At(0, 10)); spoil(c); Assert.Throws<ArgumentException>(() => new LineChartState().Set(c, 0)); }
            Refused(c => c.ToS = c.FromS); Refused(c => c.MaxValue = c.MinValue);
            Refused(c => c.Series = Enumerable.Range(0, 3).Select(i => new ChartSeries("s" + i, "", At(0))).ToArray());
            Refused(c => c.Marks = Enumerable.Range(0, 4).Select(i => new ChartMark("m" + i, "", ChartMarkKind.Action, i)).ToArray());
            Refused(c => c.Series = new[] { new ChartSeries("a", "", new[] { new ChartPoint(1, double.NaN) }) });
        }
    }
}
