// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Text.Json;
using DeviceChain.Harborpulse.Model;
using DeviceChain.Harborpulse.Model.Director;
using NUnit.Framework;

namespace DeviceChain.Harborpulse.Tests
{
    /// <summary>
    /// A MADE-UP stretch of a harbour day, for tests and layout pictures only: no platform was asked anything. Canned answers to the
    /// director's reads, in the served shape, and the offline preview's readings go through the real observer into the real recorder,
    /// so what comes out is a recording as the player writes one. It holds the pump's flush and the evening's dimming and nothing of
    /// the hours between. Its times are those of the day recorded on 2026-11-25; its run, and every token in it, is invented.
    /// </summary>
    sealed class MadeUpAdditionsDay
    {
        public static readonly DateTimeOffset Epoch = DateTimeOffset.Parse("2026-01-01T00:00:00Z", CultureInfo.InvariantCulture);
        public const double Ordered = 527, Opens = 580, Sent = 600.86, Done = 600.87, Fires = 960, Dims = 964.28, Returns = 1024.28;
        /// <summary>The run began this long before the recording did, as on a live day.</summary>
        const double Began = -0.7;
        static double Sim(double wall) => 6 + (wall - Began) / 60;
        const string WindowToken = "sample-hours", CampaignToken = "sample-dim";
        static readonly double[][] Spans = { new[] { 0.0, 4 }, new[] { 480.0, 612 }, new[] { 915.0, 1040 } };
        /// <summary>The platform holds service hours for the pumps, and the lighting campaign; without them the day is one recorded before these reads existed.</summary>
        public bool Hours = true, Campaign = true, Gated = true;
        /// <summary>When the flush went out: earlier than the opening is a platform that did not hold it.</summary>
        public double SentAt = Sent;
        /// <summary>How many of the four lamps obeyed.</summary>
        public int Lamps = 4;

        static DateTimeOffset At(double wall) => Epoch.AddTicks((long)Math.Round(wall * TimeSpan.TicksPerSecond));
        static string Ts(double wall) => At(wall).UtcDateTime.ToString("yyyy-MM-ddTHH:mm:ss.ffffffZ", CultureInfo.InvariantCulture);
        static JsonElement Json(string text) { using (var d = JsonDocument.Parse(text)) return d.RootElement.Clone(); }
        static string J(object value) => JsonSerializer.Serialize(value);

        IEnumerable<DirectorRead> Reads(HarborLayout layout, double wall)
        {
            var asked = Math.Floor(wall / 3) * 3; // each read is asked again every three seconds
            DirectorRead Read(string name, string scope, object data)
            {
                var verdict = DirectorProbeEvaluation.Evaluate(name, 200, J(new { data }), out var parsed, out var error);
                Assert.That(verdict, Is.EqualTo(DirectorProbe.PROBE_OK), error);
                return new DirectorRead(name, scope, DirectorProbe.PROBE_OK, At(asked), null, parsed, null, At(asked));
            }
            var status = asked >= Done ? "SUCCESSFUL" : asked >= SentAt ? "SENT" : "QUEUED";
            var flush = new Dictionary<string, object> { ["token"] = "sample-flush", ["deviceToken"] = "hp-pump-basin", ["name"] = "flush-well", ["status"] = status, ["queuedTime"] = Ts(Ordered),
                ["sentTime"] = asked >= SentAt ? Ts(SentAt) : null, ["respondedTime"] = asked >= Done ? Ts(Done) : null, ["payload"] = null };
            if (Gated) { flush["dispatchAfter"] = Ts(Opens); flush["maintenanceWindowToken"] = WindowToken; }
            var rows = asked >= Ordered ? new object[] { flush } : new object[0];
            yield return Read("commands", "hp-pump-basin", new { commands = new { results = rows, pagination = new { totalRecords = rows.Length } } });
            if (Hours) yield return Read("maintenance", "pumps", new { devicesByToken = layout.Devices.Where(d => d.Kind == DeviceKind.Pump).Select(d => new { token = d.Token, deviceType = new { token = "sample-pump",
                maintenanceWindow = new { token = WindowToken, name = "Pump station service slot", timezone = "UTC", slots = "[{\"day\":\"THURSDAY\",\"start\":\"00:09\",\"durationMinutes\":2}]" } } }).ToArray() });
            if (!Campaign) yield break;
            var fired = asked >= Fires + 2;
            yield return Read("campaigns", CampaignToken, new {
                campaign = new { token = CampaignToken, name = "East Quay night dim, sim day 0", enabled = true, trigger = "CALENDAR", groupToken = "sample-lamps", steps = new[] { new { type = "COMMAND", name = "set-dim", payload = "{\"level_pct\":40}" } } },
                campaignCycles = fired ? new object[] { new { key = "sample-cycle", createdAt = Ts(Fires - 30), at = Ts(Fires), resolved = 4, counts = new { pending = 0, dispatched = 4, refused = 0, skipped = 0, succeeded = asked >= Dims ? 4 : 0, inFlight = 0, failed = 0, unknown = 0 } } } : new object[0] });
        }

        public string Record(HarborLayout layout)
        {
            var source = new DirectorFixtureDay.Source(); foreach (var d in layout.Devices) source.Tokens[d.ExternalId] = d.Token;
            source.Status = ScenarioStatus.Parse(J(new { state = "RUNNING", tenant = "sample", instanceId = "sample", deviceCount = layout.Devices.Count, emitIntervalMs = 5000, scenario = new { name = "harborpulse", started = true, startedAt = Ts(Began),
                dayLengthSeconds = 1440, startHour = 6, day = 0, simHour = 6, simTime = "06:00", beat = "quiet", defects = new string[0], layoutDigest = new string('a', 64) } }));
            var preview = new PreviewSource(layout); var tap = new DirectorMeasurementTap(); DirectorReadSnapshot snapshot = null;
            var observed = new StringWriter { NewLine = "\n" }; var world = new StringWriter { NewLine = "\n" }; var none = new StringWriter();
            var recorder = new Recorder(observed, world, none, none); var observer = new DirectorObserver(layout, () => snapshot);
            foreach (var span in Spans)
                for (var wall = span[0]; wall <= span[1] + 1e-9; wall = Math.Round(wall + .25, 2))
                {
                    preview.SetTime(Sim(wall) * 3600, At(wall)); var n = 0;
                    foreach (var d in layout.Devices)
                    {
                        // Each device reports every ten seconds, not all at one instant; the quay's lamps report the moment their level moves.
                        var lamp = d.Token.StartsWith("hp-light-east-", StringComparison.Ordinal); n++;
                        var moved = lamp && (Math.Abs(wall - (Dims + .22)) < .1 || Math.Abs(wall - (Returns + .22)) < .1);
                        if (!moved && Math.Abs((wall + n * .25) % 10) > 1e-6) continue;
                        foreach (var metric in HarborObservedModel.MetricsFor(d.Kind))
                        {
                            if (!preview.TryGet(d.ExternalId, metric, out var r)) continue;
                            var at = moved ? wall - .22 : wall; var value = r.Value;
                            if (metric == Metrics.Dim && lamp && d.Index <= Lamps && at >= Dims - 1e-6 && at < Returns - 1e-6) value = 40;
                            tap.Watch(new DirectorMeasurement(d.Token, metric, Math.Round(value, 3), At(at)));
                            source.Values[d.ExternalId + "/" + metric] = new Reading(value, At(at));
                        }
                    }
                    snapshot = new DirectorReadSnapshot(Reads(layout, wall), true, measurements: tap.Records);
                    observer.Update(new DirectorInputs { Run = At(Began).ToString("O", CultureInfo.InvariantCulture), RecordingEpoch = Epoch, Now = At(wall), Sim = Sim(wall), Source = source },
                        o => recorder.Observe(wall, o), c => recorder.Coverage(wall, c));
                    Assert.That(observer.Problems, Is.Empty);
                    if (wall % 1 == 0) recorder.World(wall, J(new { sample = "/status", simHour = Sim(wall), beat = "quiet", layoutDigest = new string('a', 64), defects = new string[0], alarms = new object[0] }));
                }
            recorder.End();
            return observed.ToString() + world;
        }
    }

    /// <summary>The two chapters made to be added to the film: a flush that waits for the crew's hours, and one order that dims a quay.</summary>
    public class AdditionsTests
    {
        static readonly PresentationMap Map = new PresentationMap(Kit.Layout());
        static readonly Storyboard Story = Storyboard.Parse(DirectorKit.StoryText(), Map);
        static RecordedDay Load(string text) => RecordedDay.Load(new StringReader(text));
        static string sample;
        static string Sample => sample ?? (sample = new MadeUpAdditionsDay().Record(Kit.Layout()));
        static CutPlayer Play(RecordedDay day, List<CutFrame> frames = null)
        {
            var player = new CutPlayer(Story, StoryCut.Additions, day, Map);
            for (var i = 0; i < player.DurationS * 30; i++) { var f = player.Frame(i / 30.0); frames?.Add(f); }
            return player;
        }
        static Dictionary<string, string> Shown(CutPlayer p) => p.Trace.Where(e => e.Shown).ToDictionary(e => e.Caption, e => e.Text.Replace("\n", " / "));
        static string[] Card(IEnumerable<CutFrame> frames, string shot) => frames.Last(f => f.Shot.Id == shot).Card();

        [Test]
        public void ADayThatHoldsBothAnswersShowsBothChapters()
        {
            var frames = new List<CutFrame>(); var said = Shown(Play(Load(Sample), frames));
            Assert.That(said["ordered"], Is.EqualTo("Ordered at 14:48. It waits for the / hours when your crew is on site."));
            Assert.That(said["sent"], Is.EqualTo("Sent at 16:02, inside those hours. / Nobody had to watch the clock."));
            Assert.That(said["dimmed"], Is.EqualTo("One order for the whole quay: / 4 lamps at 40 % by 22:05."));
            Assert.That(said["back"], Is.EqualTo("Full light again by 23:05, / all 4 lamps together."));
            Assert.That(Card(frames, "10a"), Is.EqualTo(new[] { "Flush ordered at 14:48", "Waits: Pump station service slot" }));
            Assert.That(Card(frames, "10c"), Is.EqualTo(new[] { "Flush ordered at 14:48", "Waits: Pump station service slot", "Flush sent at 16:02", "Flush done" }));
            Assert.That(Card(frames, "11c"), Is.EqualTo(new[] { "Order: East Quay night dim", "4 lamps at 40 % by 22:05", "4 lamps at full light by 23:05" }));
            Assert.That(frames.SelectMany(f => f.Rail).All(n => n.CueS == null && n.Label.Length <= Storyboard.MaxRowLabel), Is.True, "a card that tells the time carries no seconds, and every row fits its line");
        }

        [Test]
        public void TheAnswersAreInTheRecordingAsThePlatformGaveThem()
        {
            var records = Load(Sample).Records;
            var hours = records.Single(o => o.Kind == "maintenance"); Assert.That(hours.Field("title"), Is.EqualTo("Pump station service slot")); Assert.That(hours.Fields["timezone"], Is.EqualTo("UTC"));
            Assert.That(hours.Fields["slots"], Does.Contain("durationMinutes")); Assert.That(hours.Sets["devices"], Is.EquivalentTo(new[] { "hp-pump-north", "hp-pump-east", "hp-pump-basin" }));
            var declared = records.Single(o => o.Kind == "campaign" && o.Status == "DECLARED"); Assert.That(declared.Fields["name"], Is.EqualTo("East Quay night dim, sim day 0")); Assert.That(declared.Fields["group"], Is.EqualTo("sample-lamps"));
            var fired = records.Last(o => o.Kind == "campaign" && o.Status == "FIRED");
            Assert.That(new[] { fired.OccurredAtS.ToString(CultureInfo.InvariantCulture), fired.Field("level"), fired.Fields["resolved"], fired.Fields["dispatched"], fired.Fields["succeeded"] }, Is.EqualTo(new[] { "960", "40", "4", "4", "4" }));
            Assert.That(records.Single(o => o.Kind == "command" && o.Status == "QUEUED").Field("held"), Is.EqualTo("true")); Assert.That(records.Single(o => o.Kind == "command" && o.Status == "SENT").Field("inWindow"), Is.EqualTo("true"));
        }

        // Each control takes one fact away; exactly the lines that stand on it go.
        [TestCase("no-hours", "ordered", "order hours")]
        [TestCase("not-held", "ordered sent", "order hours go done")]
        [TestCase("sent-early", "sent", "go")]
        [TestCase("no-campaign", "dimmed back", "plan dim full")]
        [TestCase("three-lamps", "dimmed back", "dim full")]
        public void WithoutAFactItsClaimsAreNotShown(string control, string captions, string rows)
        {
            var made = new MadeUpAdditionsDay();
            switch (control) {
                case "no-hours": made.Hours = false; break; case "not-held": made.Gated = false; break; case "sent-early": made.SentAt = MadeUpAdditionsDay.Opens - 5; break;
                case "no-campaign": made.Campaign = false; break; case "three-lamps": made.Lamps = 3; break; default: throw new ArgumentException(control);
            }
            List<CutFrame> with = new List<CutFrame>(), without = new List<CutFrame>();
            var full = Shown(Play(Load(Sample), with)).Keys; var less = Shown(Play(Load(made.Record(Kit.Layout())), without)).Keys;
            Assert.That(full.Except(less), Is.EquivalentTo(captions.Split(' '))); Assert.That(less.Except(full), Is.Empty);
            string[] Rows(List<CutFrame> frames) => frames.SelectMany(f => f.Rail).Select(n => n.Id).Distinct().ToArray();
            Assert.That(Rows(with).Except(Rows(without)), Is.EquivalentTo(rows.Split(' ')));
        }

        [Test]
        public void ADayRecordedBeforeTheseReadsClaimsNothingInTheAdditions()
        {
            RecordedDay old;
            using (var file = File.OpenRead(Path.Combine(DirectorKit.FixtureDirectory(), "day-20261125.ndjson.gz"))) using (var gz = new System.IO.Compression.GZipStream(file, System.IO.Compression.CompressionMode.Decompress)) using (var text = new StreamReader(gz)) old = RecordedDay.Load(text);
            var frames = new List<CutFrame>(); var player = Play(old, frames);
            Assert.That(player.Trace.Where(e => e.Shown && e.Kind == "claim"), Is.Empty); Assert.That(frames.SelectMany(f => f.Rail), Is.Empty);
        }

        [Test]
        public void LiveDirectionNeverPlaysTheAdditions() => Assert.That(new[] { "10", "11" }.All(id => Story.Page(id).CutsOnly), Is.True);

        /// <summary>HARBORPULSE_SAMPLE=path writes the made-up recording, for layout pictures (-hp-replay path -hp-cut additions).</summary>
        [Test]
        public void WriteTheMadeUpRecording()
        {
            var path = Environment.GetEnvironmentVariable("HARBORPULSE_SAMPLE"); if (string.IsNullOrEmpty(path)) Assert.Ignore("set HARBORPULSE_SAMPLE to a file");
            using (var output = new StreamWriter(path) { NewLine = "\n" }) Load(Sample).WriteCompact(output);
        }
    }

    static class CutFrameCard { public static string[] Card(this CutFrame frame) => frame.Rail.Select(n => n.Label).ToArray(); }
}
