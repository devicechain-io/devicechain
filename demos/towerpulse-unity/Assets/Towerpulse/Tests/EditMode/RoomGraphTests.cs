// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.IO;
using System.Linq;
using DeviceChain.Demos.Platform.Recording;
using DeviceChain.Towerpulse.Model;
using DeviceChain.Towerpulse.Plane;
using DeviceChain.Towerpulse.Recording;
using DeviceChain.Towerpulse.Story;
using NUnit.Framework;

namespace DeviceChain.Towerpulse.Tests
{
    /// <summary>
    /// The room's graph: it is drawn from what the platform reported, a point stands where it was measured and only once it was seen, the marks wait for
    /// their facts, the limit is the platform's rule or nothing, and the offline stand-in is never mixed with the platform's word.
    /// </summary>
    public class RoomGraphTests
    {
        const string Hot = "TP-VAV-T-F4-E";
        const double T = 14 * 3600 + 600;

        RoomReadings readings;
        AlarmBoard alarms;
        CommandBoard commands;

        [SetUp] public void SetUp() { readings = new RoomReadings(); alarms = new AlarmBoard(); commands = new CommandBoard(); }

        void Read(double measured, double value, double seen = double.NaN, FactSource source = FactSource.Platform, string device = Hot)
        {
            readings.Add(new RoomReading(device, measured, double.IsNaN(seen) ? measured : seen, value, source), measured.ToString("R"));
        }

        RoomGraphView At(double now, FactSource source = FactSource.Platform, double limit = 26) { return RoomGraph.Compose(Hot, readings, alarms, commands, source, limit, now); }

        [Test]
        public void ThereIsNoGraphWithoutAReading()
        {
            Assert.That(At(T), Is.Null);
            Read(T, 25, device: "TP-VAV-T-F3-E");
            Assert.That(At(T + 1), Is.Null, "another room's reading");
        }

        [Test]
        public void AReadingAppearsWhenItWasSeenAndStandsWhereItWasMeasured()
        {
            Read(T, 25.04); Read(T + 10, 25.5, seen: T + 40); Read(T + 20, 26.1);
            Assert.That(At(T + 30).Points.Select(p => p.MeasuredS), Is.EqualTo(new[] { T, T + 20 }));
            var v = At(T + 40);
            Assert.That(v.Points.Select(p => p.MeasuredS), Is.EqualTo(new[] { T, T + 10, T + 20 }), "in the order they were measured");
            Assert.That(v.Reading, Is.EqualTo("26.1 °C"));
        }

        [Test]
        public void ALastKnownValueReportedAgainIsOnePoint()
        {
            Read(T, 25); Read(T, 25, seen: T + 5);
            Assert.That(readings.Items.Count, Is.EqualTo(1));
        }

        [Test]
        public void ThePreviewAndThePlatformAreNeverMixed()
        {
            Read(T, 25); Read(T + 10, 30, source: FactSource.Preview);
            alarms.Raise(Hot, "zone-hot", "MAJOR", FactSource.Preview, T);
            var platform = At(T + 20);
            Assert.That(platform.Points.Single().Value, Is.EqualTo(25));
            Assert.That(platform.Marks, Is.Empty);
            Assert.That(platform.Title, Is.EqualTo("Meeting room temperature"));
            var preview = At(T + 20, FactSource.Preview);
            Assert.That(preview.Points.Single().Value, Is.EqualTo(30));
            Assert.That(preview.Marks.Count, Is.EqualTo(1));
            Assert.That(preview.Title, Does.EndWith("(preview)"));
        }

        [Test]
        public void TheMarksWaitForTheirFacts()
        {
            Read(T, 26.3);
            alarms.Raise(Hot, "zone-hot", "MAJOR", FactSource.Platform, T + 10);
            Assert.That(At(T + 9).Marks, Is.Empty);
            Assert.That(At(T + 10).Marks.Select(m => m.Id), Is.EqualTo(new[] { "alarm" }));
            commands.ApplyPlatform("c", Hot, Wire.BoostCooling, "QUEUED", T + 11, FactSource.Platform);
            Assert.That(At(T + 12).Marks.Count, Is.EqualTo(1), "queued is not sent");
            commands.ApplyPlatform("c", Hot, Wire.BoostCooling, "SENT", T + 13, FactSource.Platform);
            Assert.That(At(T + 14).Marks.Select(m => m.Id), Is.EqualTo(new[] { "alarm", "sent" }));
            alarms.Clear(Hot, "zone-hot", T + 100);
            var marks = At(T + 100).Marks;
            Assert.That(marks.Select(m => m.Kind), Is.EqualTo(new[] { GraphMarkKind.Alarm, GraphMarkKind.Action, GraphMarkKind.Cleared }));
            Assert.That(marks.Select(m => m.AtS), Is.EqualTo(new[] { T + 10, T + 13, T + 100 }));
        }

        [Test]
        public void ACoolingCommandFromBeforeTheAlarmIsNotItsAnswer()
        {
            Read(T, 26.3);
            commands.ApplyPlatform("old", Hot, Wire.BoostCooling, "SENT", T - 200, FactSource.Platform);
            alarms.Raise(Hot, "zone-hot", "MAJOR", FactSource.Platform, T);
            Assert.That(At(T + 1).Marks.Select(m => m.Id), Is.EqualTo(new[] { "alarm" }));
        }

        [Test]
        public void TheTimeSpanStandsStillWhileTheLineGrows()
        {
            Read(T, 25);
            var a = At(T + 1); var b = At(T + 299);
            Assert.That(b.FromS, Is.EqualTo(a.FromS));
            Assert.That(a.ToS - a.FromS, Is.EqualTo(RoomGraph.SpanS));
            Assert.That(a.ToS, Is.GreaterThanOrEqualTo(T + 299 + RoomGraph.LeadS));
            Assert.That(a.FromLabel, Is.EqualTo("13:50"));
            Assert.That(a.ToLabel, Is.EqualTo("14:30"));
        }

        [Test]
        public void NoWordOnTheGraphIsAnEngineersWord()
        {
            foreach (var w in new[] { RoomGraph.Title, RoomGraph.PreviewSuffix, RoomGraph.GapLabel, RoomGraph.AlarmLabel, RoomGraph.ActionLabel, RoomGraph.ClearedLabel, RoomGraph.LimitText(26) })
                Assert.That(StoryBinding.EngineerWord(w), Is.Null, w);
        }

        // ---- the limit

        static string Answer(string definition, string token = "tp-rule-zone-hot")
        {
            return @"{""deviceProfilesByToken"":[{""token"":""tp-vav-profile"",""detectionRules"":[{""token"":""tp-rule-co2"",""definition"":""{\""op\"":\""gt\"",\""metric\"":\""co2_ppm\"",\""threshold\"":1000}""},{""token"":"""
                + token + @""",""definition"":""" + definition.Replace("\"", "\\\"") + @"""}]}]}";
        }

        [Test]
        public void TheLimitIsTheRulesOwnThreshold()
        {
            Assert.That(ComfortRule.LimitC(Answer(@"{""type"":""aggregate"",""agg"":""avg"",""metric"":""temp_c"",""op"":""gt"",""threshold"":25.5}")), Is.EqualTo(25.5));
            Read(T, 25);
            Assert.That(At(T, limit: 25.5).LimitLabel, Is.EqualTo("Comfort limit 25.5 °C"));
        }

        [Test]
        public void ARuleThatCannotBeReadGivesNoLimit()
        {
            Assert.That(ComfortRule.LimitC(Answer(@"{""metric"":""temp_c"",""op"":""lt"",""threshold"":18}")), Is.NaN, "a too-cold rule");
            Assert.That(ComfortRule.LimitC(Answer(@"{""metric"":""temp_c"",""op"":""gt"",""threshold"":26}", "tp-rule-other")), Is.NaN, "another rule");
            foreach (var bad in new[] { "", "null", "{}", @"{""deviceProfilesByToken"":[]}", Answer("not json") }) Assert.That(ComfortRule.LimitC(bad), Is.NaN, bad);
            Read(T, 25);
            var v = At(T, limit: double.NaN);
            Assert.That(v.LimitLabel, Is.Empty);
            Assert.That(v.LimitC, Is.NaN);
        }

        // ---- the recording and the stand-in

        [Test]
        public void ARecordingsGraphIsThePlatformsReadingsOnTheModelClock()
        {
            var dir = Path.Combine(Path.GetTempPath(), "tp-graph-" + Guid.NewGuid().ToString("N"));
            var start = new DateTimeOffset(2026, 10, 29, 13, 54, 0, TimeSpan.Zero);
            double now = 0;
            try
            {
                var header = new RunHeader { Instance = "tp", Tenant = "t" };
                header.Devices.Add(new RunDevice { Id = Hot, Token = "tok-hot", Kind = "vav" });
                header.Devices.Add(new RunDevice { Id = "TP-VAV-T-F3-E", Token = "tok-other", Kind = "vav" });
                var info = new TowerpulseRunInfo { ModelVersion = TowerDay.ModelVersion, ManifestId = "towerpulse", Seed = 7, StartHour = 13.9, Speed = 2, ComfortLimitC = 26 };
                using (var r = TowerpulseRecorder.Create(dir, header, info, () => now, () => start.AddSeconds(now)))
                {
                    now = 100; // model 14:00:00 with a plane that began 10 s after the recorder, at twice the wall's pace
                    r.Fact(StoryFact.Alarm(Hot, "zone-hot", "MAJOR", true, FactSource.Platform, 13.9 * 3600 + 180));
                    foreach (var (token, name, value) in new[] { ("tok-hot", "temp_c", 26.4), ("tok-other", "temp_c", 20), ("tok-hot", "co2_ppm", 700) })
                    {
                        var l = ObservedLine.Of(ObservedKinds.Measurement);
                        l.Device = token; l.Name = name; l.Value = value; l.OccurredAt = start.AddSeconds(97); l.ObservedAt = start.AddSeconds(100);
                        r.Observe(l);
                    }
                    r.Sample(Hot, new System.Collections.Generic.Dictionary<string, double> { { "temp_c", 99 } }, start.AddSeconds(98), start.AddSeconds(99));
                }
                var rec = TowerpulseRecording.Open(Directory.GetDirectories(dir)[0]);
                Assert.That(rec.Info.ComfortLimitC, Is.EqualTo(26));
                var only = rec.PlatformReadings(Hot, Wire.Temp).Items.Single();
                Assert.That(only.Value, Is.EqualTo(26.4), "the platform's word, not the 99 the device sent");
                Assert.That(only.Source, Is.EqualTo(FactSource.Platform));
                Assert.That(only.SeenS, Is.EqualTo(13.9 * 3600 + 180).Within(0.01));
                Assert.That(only.MeasuredS, Is.EqualTo(13.9 * 3600 + 174).Within(0.01), "three wall seconds are six on this clock");
            }
            finally { if (Directory.Exists(dir)) Directory.Delete(dir, true); }
        }

        [Test]
        public void ARecordingWithoutALimitHasNone()
        {
            var info = new TowerpulseRunInfo { ModelVersion = "m", ManifestId = "towerpulse", Seed = 1 };
            var json = info.ToJson(null);
            Assert.That(json, Does.Not.Contain("comfortLimitC"));
            Assert.That(TowerpulseRunInfo.Parse(json).ComfortLimitC, Is.NaN);
        }

        [Test]
        public void TheOfflineDayTellsTheWholeStoryAndSaysItIsAPreview()
        {
            var plane = new TowerPlane(1, PlaneClock.FromHour(13.5, 1));
            var ledger = new CommandLedger();
            var preview = new OfflinePreview(plane, commands, alarms, ledger, readings);
            for (double wall = 5; wall <= 3600; wall += 5) { plane.Advance(wall); preview.Step(); commands.Sync(ledger, plane.Model.TimeS); }
            Assert.That(readings.Items.All(r => r.Source == FactSource.Preview), Is.True);
            Assert.That(At(plane.Model.TimeS), Is.Null, "none of it is the platform's");
            var alarm = alarms.Find(Hot, "zone-hot");
            Assert.That(alarm, Is.Not.Null);
            Assert.That(alarm.Active, Is.False);
            var v = At(alarm.ClearedAtS + 60, FactSource.Preview, OfflinePreview.HotC);
            Assert.That(v.Marks.Count, Is.EqualTo(3));
            Assert.That(v.Points.Max(p => p.Value), Is.GreaterThan(OfflinePreview.HotC));
            Assert.That(v.Points[v.Points.Count - 1].Value, Is.LessThan(OfflinePreview.HotC));
            for (int i = 1; i < v.Points.Count; i++) Assert.That(v.Points[i].MeasuredS - v.Points[i - 1].MeasuredS, Is.LessThan(RoomGraph.GapReadings * OfflinePreview.ReadingS));
            TestContext.WriteLine("raised " + TimeClock.Format(alarm.RaisedAtS) + " cleared " + TimeClock.Format(alarm.ClearedAtS) + " peak " + v.Points.Max(p => p.Value) + " marks " + string.Join(" ", v.Marks.Select(m => TimeClock.Format(m.AtS))));
        }
    }
}
