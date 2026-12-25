// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.IO;
using System.Linq;
using DeviceChain.Towerpulse.Story;
using NUnit.Framework;

namespace DeviceChain.Towerpulse.Tests
{
    /// <summary>
    /// The story look's plan fields and what they bind to: a story plan reads strictly, a classic file is unchanged, and a caption or a chain row is shown
    /// only once the replayed boards hold the recorded fact it names (never on a timer, and an alarm or a command only on the platform's word).
    /// </summary>
    public class StoryLookTests
    {
        const string Pose = @"{ ""pos"": [0, 10, -30], ""look"": [0, 5, 0], ""fov"": 40 }";
        const string Hot = "TP-VAV-T-F4-E";

        static string Plan(string shots, string look = @"""look"": ""story"", ""place"": ""simulated campus"", ")
        {
            return @"{ ""version"": 1, " + look + @"""shots"": [ " + shots + " ] }";
        }

        static string Shot(string extra, string id = "b3", double start = 0, double duration = 5, string caption = "DeviceChain turns up the cooling in that room")
        {
            return @"{ ""id"": """ + id + @""", ""caption"": """ + caption + @""", ""startS"": " + start + @", ""durationS"": " + duration + @", ""run"": ""A"", ""modelFromHour"": 14.2, ""modelToHour"": 14.201389, "
                + (extra.Length > 0 ? extra + ", " : "") + @"""from"": " + Pose + @", ""to"": " + Pose.Replace("-30", "-20") + " }";
        }

        const string AlarmRaised = @"{ ""k"": ""alarm"", ""dev"": ""TP-VAV-T-F4-E"", ""key"": ""zone-hot"", ""state"": ""raised"" }";
        const string Sent = @"{ ""k"": ""command"", ""dev"": ""TP-VAV-T-F4-E"", ""key"": ""boost-cooling"", ""status"": ""SENT"" }";
        const string Reading = @"{ ""k"": ""reading"", ""dev"": ""TP-VAV-T-F4-E"", ""key"": ""temp_c"", ""atHour"": 14.2 }";

        static string Row(string id, string text, string kind, string fact, string cue = null)
        {
            return @"{ ""id"": """ + id + @""", ""text"": """ + text + @""", ""kind"": """ + kind + @""", ""fact"": " + fact + (cue != null ? @", ""cueS"": " + cue : "") + " }";
        }

        static string Rows(params string[] rows) { return @"""chain"": [ " + string.Join(", ", rows) + " ]"; }

        static ShotFile.Result Parse(string json) { return ShotFile.Parse(json); }

        // ---- the plan

        [Test]
        public void AStoryPlanReadsItsFields()
        {
            var r = Parse(Plan(Shot(@"""kicker"": ""What DeviceChain did"", ""captionTone"": ""platform"", ""captionFact"": " + Sent + @", ""pin"": ""TP-VAV-T-F4-E"", ""stripChip"": ""11 min later"", ""hudExitS"": 4.5, "
                + Rows(Row("hot", "Room reaches 26.2 °C", "scenario", Reading), Row("alarm", "Alarm: room too warm", "platform", AlarmRaised, "12")))));
            Assert.That(r.Ok, Is.True, r.Report());
            Assert.That(r.List.Story, Is.True);
            Assert.That(r.List.Place, Is.EqualTo("simulated campus"));
            var s = r.List.Shots[0];
            Assert.That(s.Kicker, Is.EqualTo("What DeviceChain did"));
            Assert.That(s.CaptionTone, Is.EqualTo(StoryTone.Platform));
            Assert.That(s.CaptionFact.Kind, Is.EqualTo(FactKindSelector.Command));
            Assert.That(s.CaptionFact.Status, Is.EqualTo("SENT"));
            Assert.That(s.Pin, Is.EqualTo(Hot));
            Assert.That(s.StripChip, Is.EqualTo("11 min later"));
            Assert.That(s.HudExitS, Is.EqualTo(4.5));
            Assert.That(s.Chain.Select(c => c.Id), Is.EqualTo(new[] { "hot", "alarm" }));
            Assert.That(s.Chain[0].Kind, Is.EqualTo(StoryTone.Scenario));
            Assert.That(double.IsNaN(s.Chain[0].CueS), Is.True);
            Assert.That(s.Chain[1].CueS, Is.EqualTo(12));
            Assert.That(s.Chain[1].Fact.State, Is.EqualTo("raised"));
        }

        [Test]
        public void TheLookDefaultsToClassicAndAnUnknownLookIsRefused()
        {
            Assert.That(Parse(Plan(Shot(""), "")).List.Story, Is.False);
            Assert.That(Parse(Plan(Shot(""), @"""look"": ""classic"", ")).Ok, Is.True);
            Assert.That(Parse(Plan(Shot(""), @"""look"": ""cinema"", ")).Ok, Is.False);
        }

        [Test]
        public void TheCommittedClassicFilesStillReadAsClassic()
        {
            foreach (var rel in new[] { "demos/towerpulse-unity/Assets/Towerpulse/Data/shots.json", "demos/towerpulse-unity/tools/take/take-plan.json" })
            {
                var r = Parse(File.ReadAllText(Repo(rel)));
                Assert.That(r.Ok, Is.True, rel + ": " + r.Report());
                Assert.That(r.List.Story, Is.False, rel);
                Assert.That(r.List.Shots.All(s => s.Chain.Count == 0 && s.CaptionFact == null), Is.True, rel);
            }
        }

        [Test]
        public void AStoryFieldInAClassicFileIsRefused()
        {
            foreach (var extra in new[] { @"""kicker"": ""x""", @"""captionTone"": ""scenario""", @"""pin"": ""X""", @"""stripChip"": ""x""", @"""hudExitS"": 1", Rows(Row("a", "x", "scenario", Reading)) })
            {
                var r = Parse(Plan(Shot(extra), ""));
                Assert.That(r.Ok, Is.False, extra);
                StringAssert.Contains("story field", r.Report());
            }
            Assert.That(Parse(Plan(Shot(""), @"""place"": ""x"", ")).Ok, Is.False, "a place belongs to a story plan");
        }

        [Test]
        public void APlatformCaptionMustWaitForAPlatformFact()
        {
            var r = Parse(Plan(Shot(@"""captionTone"": ""platform""")));
            Assert.That(r.Ok, Is.False);
            StringAssert.Contains("captionFact", r.Report());
            Assert.That(Parse(Plan(Shot(@"""captionTone"": ""platform"", ""captionFact"": " + Reading))).Ok, Is.False, "a device reading is not the platform's record");
            Assert.That(Parse(Plan(Shot(@"""captionTone"": ""platform"", ""captionFact"": " + Sent))).Ok, Is.True);
            Assert.That(Parse(Plan(Shot(@"""captionTone"": ""scenario"""))).Ok, Is.True, "a scenario caption may stand from the first frame");
        }

        [Test]
        public void AFifthRowIsRefused()
        {
            var four = Enumerable.Range(0, 4).Select(i => Row("r" + i, "row " + i, "platform", AlarmRaised)).ToArray();
            Assert.That(Parse(Plan(Shot(Rows(four)))).Ok, Is.True);
            var r = Parse(Plan(Shot(Rows(four.Concat(new[] { Row("r4", "row 4", "platform", AlarmRaised) }).ToArray()))));
            Assert.That(r.Ok, Is.False);
            StringAssert.Contains("at most 4", r.Report());
        }

        [Test]
        public void AStoryShotUnderFourSecondsIsRefused()
        {
            Assert.That(Parse(Plan(Shot("", duration: 4))).Ok, Is.True);
            var r = Parse(Plan(Shot("", duration: 3.5)));
            Assert.That(r.Ok, Is.False);
            StringAssert.Contains("at least 4", r.Report());
            Assert.That(Parse(Plan(Shot("", duration: 3.5), "")).Ok, Is.True, "the limit is the story look's, a classic plan keeps its own");
        }

        [Test]
        public void RowsAndFactsAreReadStrictly()
        {
            Assert.That(Parse(Plan(Shot(Rows(@"{ ""id"": ""a"", ""text"": ""x"", ""kind"": ""platform"" }")))).Ok, Is.False, "a row with no fact");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", Reading))))).Ok, Is.False, "a platform row on a device reading");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "nobody", AlarmRaised))))).Ok, Is.False, "an unknown kind");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", new string('x', 41), "platform", AlarmRaised))))).Ok, Is.False, "a row over 40 characters");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", AlarmRaised), Row("a", "y", "platform", Sent))))).Ok, Is.False, "an id used twice");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", AlarmRaised, "-1"))))).Ok, Is.False, "a negative cue");
            Assert.That(Parse(Plan(Shot(Rows(@"{ ""id"": ""a"", ""text"": ""x"", ""kind"": ""platform"", ""fact"": " + AlarmRaised + @", ""colour"": ""red"" }")))).Ok, Is.False, "an unknown row key");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", @"{ ""k"": ""alarm"", ""dev"": ""X"", ""key"": ""k"" }"))))).Ok, Is.False, "an alarm fact with no state");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", @"{ ""k"": ""alarm"", ""dev"": ""X"", ""key"": ""k"", ""state"": ""gone"" }"))))).Ok, Is.False, "an unknown alarm state");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", @"{ ""k"": ""command"", ""dev"": ""X"", ""key"": ""k"", ""status"": ""QUEUED"" }"))))).Ok, Is.False, "a status the story does not claim");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", @"{ ""k"": ""command"", ""dev"": ""X"", ""key"": ""k"", ""status"": ""SENT"", ""state"": ""raised"" }"))))).Ok, Is.False, "a command fact with an alarm's field");
            Assert.That(Parse(Plan(Shot(Rows(Row("a", "x", "platform", @"{ ""k"": ""weather"", ""dev"": ""X"", ""key"": ""k"" }"))))).Ok, Is.False, "an unknown fact kind");
            Assert.That(Parse(Plan(Shot(@"""hudExitS"": 9"))).Ok, Is.False, "the HUD goes out within the shot");
            Assert.That(Parse(Plan(Shot(@"""kicker"": """ + new string('k', 49) + @""""))).Ok, Is.False, "a kicker over 48 characters");
            Assert.That(Parse(Plan(Shot("", caption: new string('c', 91)))).Ok, Is.False, "a caption over 90 characters");
            Assert.That(Parse(Plan(Shot("", caption: "one\\ntwo\\nthree"))).Ok, Is.False, "a caption over two lines");
            Assert.That(Parse(Plan(Shot("", caption: "one\\ntwo"))).Ok, Is.True, "two lines are fine");
        }

        // ---- what the facts say

        static FactSelector Alarm(string state) { return new FactSelector { Kind = FactKindSelector.Alarm, Device = Hot, Key = "zone-hot", State = state }; }
        static FactSelector Command(string status) { return new FactSelector { Kind = FactKindSelector.Command, Device = Hot, Key = "boost-cooling", Status = status }; }

        [Test]
        public void AnAlarmFactHoldsOnlyFromTheRecordedRaiseOnAndActiveOnlyUntilTheClear()
        {
            var alarms = new AlarmBoard();
            Assert.That(StoryBinding.Holds(Alarm("raised"), null, alarms, 100), Is.False, "nothing raised yet");
            Assert.That(StoryBinding.Holds(Alarm("active"), null, alarms, 100), Is.False);
            alarms.Raise(Hot, "zone-hot", "MAJOR", FactSource.Platform, 200);
            Assert.That(StoryBinding.Holds(Alarm("raised"), null, alarms, 199), Is.False, "a fact on the board from a later model time does not hold earlier");
            Assert.That(StoryBinding.Holds(Alarm("raised"), null, alarms, 200), Is.True);
            Assert.That(StoryBinding.Holds(Alarm("active"), null, alarms, 200), Is.True);
            Assert.That(StoryBinding.Holds(Alarm("cleared"), null, alarms, 200), Is.False);
            alarms.Clear(Hot, "zone-hot", 300);
            Assert.That(StoryBinding.Holds(Alarm("active"), null, alarms, 300), Is.False, "a cleared alarm is not active");
            Assert.That(StoryBinding.Holds(Alarm("raised"), null, alarms, 300), Is.True, "it was still raised: the row that says so stays");
            Assert.That(StoryBinding.Holds(Alarm("cleared"), null, alarms, 300), Is.True);
        }

        [Test]
        public void OnlyThePlatformsWordRaisesAnAlarmFact()
        {
            var alarms = new AlarmBoard();
            alarms.Raise(Hot, "zone-hot", "MAJOR", FactSource.Preview, 200);
            Assert.That(StoryBinding.Holds(Alarm("raised"), null, alarms, 300), Is.False, "a preview is not the record");
            var other = new AlarmBoard();
            other.Raise("TP-VAV-T-F3-E", "zone-hot", "MAJOR", FactSource.Platform, 200);
            Assert.That(StoryBinding.Holds(Alarm("raised"), null, other, 300), Is.False, "another room's alarm");
        }

        [Test]
        public void ACommandFactWaitsForThePlatformNotTheDevice()
        {
            var commands = new CommandBoard();
            var ledger = new Plane.CommandLedger();
            ledger.Received("c-1", Hot, "boost-cooling", 210);
            commands.Sync(ledger, 210);
            Assert.That(commands.Cards[0].Delivered, Is.True, "the device has it");
            Assert.That(StoryBinding.Holds(Command("SENT"), commands, null, 215), Is.False, "the device's word is not the platform's record");
            commands.ApplyPlatform("c-1", Hot, "boost-cooling", "SENT", 216);
            Assert.That(StoryBinding.Holds(Command("SENT"), commands, null, 216), Is.True);
            Assert.That(StoryBinding.Holds(Command("SENT"), commands, null, 215.5), Is.False, "not before the model time the platform said it");
            Assert.That(StoryBinding.Holds(Command("SUCCESSFUL"), commands, null, 400), Is.False);
            ledger.Answered("c-1", true, "", 500);
            commands.Sync(ledger, 500);
            Assert.That(commands.Cards[0].Done, Is.True, "the device says it is done");
            Assert.That(StoryBinding.Holds(Command("SUCCESSFUL"), commands, null, 500), Is.False, "the platform has not said so");
            commands.ApplyPlatform("c-1", Hot, "boost-cooling", "SUCCESSFUL", 505);
            Assert.That(StoryBinding.Holds(Command("SUCCESSFUL"), commands, null, 505), Is.True);
        }

        [Test]
        public void APlatformSuccessAlsoStandsForSent()
        {
            var commands = new CommandBoard();
            commands.ApplyPlatform("c-1", Hot, "boost-cooling", "SUCCESSFUL", 300);
            Assert.That(StoryBinding.Holds(Command("SENT"), commands, null, 300), Is.True);
        }

        [Test]
        public void AReadingHoldsFromItsModelHour()
        {
            var sel = new FactSelector { Kind = FactKindSelector.Reading, Device = Hot, Key = "temp_c", AtHour = 14.2 };
            Assert.That(StoryBinding.Holds(sel, null, null, 14.2 * 3600 - 1), Is.False);
            Assert.That(StoryBinding.Holds(sel, null, null, 14.2 * 3600), Is.True);
        }

        // ---- what the look draws

        static ShotList StoryPlan()
        {
            var r = Parse(Plan(Shot(@"""kicker"": ""What DeviceChain did"", ""captionTone"": ""platform"", ""captionFact"": " + Sent + @", ""pin"": ""TP-VAV-T-F4-E"", ""hudExitS"": 4.5, "
                + Rows(Row("hot", "Room reaches 26.2 °C", "scenario", Reading), Row("alarm", "Alarm: room too warm", "platform", AlarmRaised, "12"), Row("sent", "More cooling sent to the room", "platform", Sent, "0")))));
            Assert.That(r.Ok, Is.True, r.Report());
            return r.List;
        }

        [Test]
        public void TheCaptionAndEachRowWaitForTheirFact()
        {
            var plan = StoryPlan();
            var alarms = new AlarmBoard();
            var commands = new CommandBoard();
            double sim = 14.2 * 3600 + 1;
            var v = StoryBinding.Compose(plan, 1, commands, alarms, sim);
            Assert.That(v.Caption, Is.Empty, "the platform caption waits for SENT");
            Assert.That(v.Rows.Select(r => r.Id), Is.EqualTo(new[] { "hot" }));
            alarms.Raise(Hot, "zone-hot", "MAJOR", FactSource.Platform, sim);
            v = StoryBinding.Compose(plan, 1.5, commands, alarms, sim + 0.5);
            Assert.That(v.Rows.Select(r => r.Id), Is.EqualTo(new[] { "hot", "alarm" }));
            Assert.That(v.Caption, Is.Empty);
            commands.ApplyPlatform("c-1", Hot, "boost-cooling", "SENT", sim + 0.6);
            v = StoryBinding.Compose(plan, 2, commands, alarms, sim + 1);
            Assert.That(v.Caption, Is.EqualTo("DeviceChain turns up the cooling in that room"));
            Assert.That(v.Kicker, Is.EqualTo("What DeviceChain did"));
            Assert.That(v.CaptionTone, Is.EqualTo(StoryTone.Platform));
            Assert.That(v.Rows.Select(r => r.Id), Is.EqualTo(new[] { "hot", "alarm", "sent" }));
            Assert.That(v.Place, Is.EqualTo("simulated campus"));
            Assert.That(v.Clock, Is.EqualTo("14:12"));
            Assert.That(v.PinDevice, Is.EqualTo(Hot));
            Assert.That(v.CardExitAtS, Is.EqualTo(4.5));
            v = StoryBinding.Compose(plan, 4.6, commands, alarms, sim + 3.6);
            Assert.That(v.Caption, Is.Empty, "the HUD has gone out");
        }

        [Test]
        public void TheLookDrawsOnlyThePlansWordsAndNoEngineersWord()
        {
            var plan = StoryPlan();
            var alarms = new AlarmBoard();
            var commands = new CommandBoard();
            double sim = 14.2 * 3600 + 1;
            alarms.Raise(Hot, "zone-hot", "MAJOR", FactSource.Platform, sim);
            commands.ApplyPlatform("c-1", Hot, "boost-cooling", "SENT", sim);
            var v = StoryBinding.Compose(plan, 2, commands, alarms, sim + 1);
            var planWords = plan.Shots.SelectMany(s => new[] { s.Caption, s.Kicker }.Concat(s.Chain.Select(c => c.Text))).ToList();
            foreach (var text in v.Strings().Concat(new[] { v.Place, v.Clock, v.StripChip }))
            {
                Assert.That(StoryBinding.EngineerWord(text), Is.Null, text);
                if (text != v.Place && text != v.Clock && text != v.StripChip) Assert.That(planWords, Does.Contain(text));
            }
        }

        [TestCase("Alarm on zone-hot", "zone-hot")]
        [TestCase("REPLAY  run-20261029T140000Z", "run-")]
        [TestCase("TP-VAV-T-F4-E is hot", "TP-")]
        [TestCase("command 3fa85f64 sent", "3fa85f64")]
        [TestCase("status SENT", "SENT")]
        [TestCase("platform: as recorded", "as recorded")]
        public void TheEngineersWordsAreCaught(string text, string word)
        {
            Assert.That(StoryBinding.EngineerWord(text), Is.EqualTo(word));
        }

        [TestCase("Fourteen people in a fourth-floor meeting room")]
        [TestCase("It's 26 °C in there. It should be 24.")]
        [TestCase("More cooling sent to the room")]
        [TestCase("Back to 24 °C. The meeting carried on.")]
        public void PlainWordsAreNotCaught(string text)
        {
            Assert.That(StoryBinding.EngineerWord(text), Is.Null);
        }

        static string Repo(string rel)
        {
            foreach (var start in new[] { AppContext.BaseDirectory, Environment.CurrentDirectory })
            {
                var dir = new DirectoryInfo(start);
                while (dir != null)
                {
                    var p = Path.Combine(dir.FullName, rel);
                    if (File.Exists(p)) return p;
                    dir = dir.Parent;
                }
            }
            Assert.Fail("cannot find " + rel);
            return null;
        }
    }
}
