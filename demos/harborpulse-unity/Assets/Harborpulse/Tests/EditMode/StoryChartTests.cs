// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Linq;
using DeviceChain.Demos.Hud;
using DeviceChain.Harborpulse.Model.Director;
using NUnit.Framework;

namespace DeviceChain.Harborpulse.Tests
{
    /// <summary>The story's two charts: only recorded readings and events are on them, each at its own time.</summary>
    public class StoryChartTests
    {
        static double Sim(double wall) => 6 + wall / 60;
        static Observation Reading(string device, string key, double occurred, double value, double? observed = null)
            => DirectorKit.O("measure", device, key, "", Sim(occurred), observed ?? occurred, device + key + occurred, "", fields: new Dictionary<string, string> { ["value"] = value.ToString("R", System.Globalization.CultureInfo.InvariantCulture) }, occurred: occurred);
        static Observation Alarm(string status, double occurred, double observed) => DirectorKit.O("alarm", "hp-pump-north", "wet-well-high", status, Sim(occurred), observed, "alarm-1", occurred: occurred);
        static LineChart At(StoryChartReader reader, string page, ObservationStore store, double now)
        {
            var p = DirectorKit.Story().Page(page);
            return reader.At(p.Chart, store, new EvidenceContext("run", p.FromSim, p.ToSim, now, nowSim: Sim(now)), Kit.Layout());
        }
        static ObservationStore Store(params Observation[] rows) { var s = new ObservationStore(); foreach (var o in rows) s.Add(o); return s; }

        [Test]
        public void TheWellChartShowsWhyTheAlarmWasRaisedOneRecordedStepAtATime()
        {
            var store = Store(Reading("hp-pump-north", "wet_well_m", 684, 2.388), Reading("hp-pump-north", "wet_well_m", 689, 2.515), Reading("hp-pump-north", "wet_well_m", 694, 2.391), Reading("hp-pump-east", "wet_well_m", 689, 9),
                Alarm("RAISED", 689, 691), Alarm("CLEARED", 694, 697), DirectorKit.O("command", "hp-pump-north", "start-pump", "SENT", Sim(690), 692, "cmd", occurred: 690));
            var reader = new StoryChartReader();
            var c = At(reader, "4", store, 690); Assert.That(c.Series.Single().Points.Select(p => p.Value), Is.EqualTo(new[] { 2.388, 2.515 }), "nothing the record did not hold yet"); Assert.That(c.Marks, Is.Empty);
            Assert.That(c.Limit, Is.EqualTo(Kit.Layout().Levels.WetWellHighM)); Assert.That(c.LimitLabel, Is.EqualTo("Alarm level 2.5 m")); Assert.That(c.Reading, Is.EqualTo("2.5 m"));
            c = At(reader, "4", store, 691.5); Assert.That(c.Marks.Select(m => m.Id), Is.EqualTo(new[] { "raised" })); Assert.That(c.Marks[0].AtS, Is.EqualTo(Sim(689) * 3600).Within(1e-6), "at the time it was raised, not the time it was read");
            c = At(reader, "4", store, 700); Assert.That(c.Marks.Select(m => m.Label), Is.EqualTo(new[] { "Alarm raised", "Pump told to start", "Alarm cleared" }));
            Assert.That(c.Marks.Select(m => m.Kind), Is.EqualTo(new[] { ChartMarkKind.Alarm, ChartMarkKind.Action, ChartMarkKind.Cleared })); Assert.That(c.Reading, Is.EqualTo("2.4 m"));
            Assert.That(At(reader, "4", store, 701), Is.SameAs(c), "the same chart while nothing on it changes"); Assert.That(c.NowS, Is.EqualTo(Sim(701) * 3600).Within(1e-6));
        }

        [Test]
        public void TheChargersGapFillsWithTheReadingsTheyKeptEachAtItsOwnTime()
        {
            const string e1 = "hp-charger-east-1", e2 = "hp-charger-east-2", key = "connector_temp_c";
            var rows = new List<Observation>();
            foreach (var d in new[] { e1, e2 }) { rows.Add(Reading(d, key, 815, 35)); rows.Add(Reading(d, key, 820, 34)); for (var t = 915; t <= 945; t += 5) rows.Add(Reading(d, key, t, 22)); }
            for (var t = 825; t < 915; t += 5) { rows.Add(Reading(e1, key, t, 25, t < 870 ? 916 : 921)); rows.Add(Reading(e2, key, t, 24, 940)); }
            var store = Store(rows.ToArray()); var reader = new StoryChartReader(); var state = new LineChartState();
            ChartDraw Draw(double now) { var c = At(reader, "7", store, now); state.Set(c, now); return state.Draw(now); }
            Assert.That(At(new StoryChartReader(), "7", store, 915).Series.Select(s => s.Label), Is.EqualTo(new[] { "Charger E1", "Charger E2" }));
            float X(double wall) => (float)((Sim(wall) - 19) / 3);
            var gap = Draw(915).Gaps.Single(); Assert.That(new[] { gap.X0, gap.X1 }, Is.EqualTo(new[] { X(820), X(915) }).Within(1e-4));
            Draw(917); var late = Draw(918); Assert.That(late.Strokes.Count(s => s.Series == 0), Is.EqualTo(10), "the first batch is in, up to where it ends"); Assert.That(late.Strokes.Any(s => s.Fresh > 0), Is.True);
            Assert.That(late.Strokes.Where(s => s.Series == 0).Where(s => s.X1 < X(900)).Max(s => s.X1), Is.EqualTo(X(865)).Within(1e-4));
            Draw(922); Assert.That(Draw(930).Gaps, Has.Count.EqualTo(1), "the other charger is still missing");
            Draw(941); Draw(945); var all = Draw(946); Assert.That(all.Gaps, Is.Empty); Assert.That(all.Strokes.Count(s => s.Series == 1), Is.EqualTo(26));
        }

        [Test]
        public void EveryShotThatShowsAChartHasOneAndBothFilmsShowBoth()
        {
            foreach (var cut in DirectorKit.Story().Cuts.Where(c => c.Id != StoryCut.Additions)) Assert.That(cut.Segments.Where(s => s.Chart).Select(s => s.Shot), Is.EqualTo(new[] { "4d", "4e", "4f", "7a", "7b" }), cut.Id);
        }

        [TestCase("key")] [TestCase("device")] [TestCase("three")] [TestCase("span")] [TestCase("limit")] [TestCase("typed-limit")] [TestCase("mark-kind")] [TestCase("digit")] [TestCase("no-chart")]
        public void AChartThatIsWrongIsRefused(string rule)
        {
            var root = DirectorKit.Object(DirectorKit.StoryText()); var pages = DirectorKit.Arr(root["pages"]).Select(DirectorKit.Obj).ToArray(); var chart = DirectorKit.Obj(pages.First(p => (string)p["id"] == "4")["chart"]);
            var mark = DirectorKit.Obj(DirectorKit.Arr(chart["marks"])[0]);
            switch (rule)
            {
                case "key": chart["value"] = 1; break; case "device": chart["devices"] = new List<object> { "hp-unknown" }; break;
                case "three": chart["devices"] = new List<object> { "hp-pump-north", "hp-pump-east", "hp-pump-basin" }; break;
                case "span": chart["toSim"] = 16.0; break; case "limit": chart["limit"] = "somethingElse"; break; case "typed-limit": chart["limitLabel"] = "Alarm level"; break;
                case "mark-kind": mark["kind"] = "scenario"; break; case "digit": mark["label"] = "Alarm 1"; break;
                case "no-chart": DirectorKit.Obj(DirectorKit.Arr(pages[0]["shots"])[0])["chart"] = true; break;
            }
            Assert.Throws<FormatException>(() => Storyboard.Parse(DirectorKit.Json(root), new PresentationMap(Kit.Layout())));
        }
    }
}
