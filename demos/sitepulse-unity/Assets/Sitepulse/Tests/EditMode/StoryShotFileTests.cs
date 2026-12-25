// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.IO;
using System.Linq;
using DeviceChain.Sitepulse.Replay;
using NUnit.Framework;
using UnityEngine;

namespace DeviceChain.Sitepulse.Tests
{
    /// <summary>The story look of a shots file: what it may say, and that whatever speaks for the platform is tied to a recorded event.</summary>
    public sealed class StoryShotFileTests
    {
        static string Tools => Path.GetFullPath(Path.Combine(Application.dataPath, "..", "tools", "shots"));

        const string Camera = "\"camera\":{\"rig\":\"follow\",\"target\":\"SP-HL-0006\"}";
        const string Start = "\"startEvent\":{\"kind\":\"alarm\",\"key\":\"low-fuel\",\"state\":\"ACTIVE\",\"device\":\"SP-HL-0006\"}";
        const string Sent = "{\"kind\":\"command\",\"name\":\"goto-refuel\",\"status\":\"SENT\",\"device\":\"SP-HL-0006\"}";

        static string File(string look, string extra) =>
            "{\"fps\":30" + (look != null ? ",\"look\":\"" + look + "\"" : "") + ",\"shots\":[{\"name\":\"a\"," + Start + ",\"duration\":6," + Camera + extra + "}]}";

        static void Refused(string json, string fragment)
        {
            var e = Assert.Throws<ShotException>(() => ShotFile.Parse(json));
            StringAssert.Contains(fragment, e.Message);
        }

        [Test]
        public void TheV2TestFileIsAStoryFileAndEveryPlatformCaptionIsTiedToARecordedEvent()
        {
            var file = ShotFile.Parse(System.IO.File.ReadAllText(Path.Combine(Tools, "sitepulse-v2-test.json")));
            Assert.IsTrue(file.Story);
            Assert.IsTrue(file.Continuous);
            foreach (var shot in file.Shots)
            {
                Assert.GreaterOrEqual(shot.Duration, 6.0, shot.Name + ": every beat is at least six seconds");
                Assert.IsFalse(shot.Layers.Cards, shot.Name + ": the story look draws no floating machine cards");
                Assert.IsTrue(shot.Chain.All(r => r.Event != null), shot.Name);
                Assert.IsTrue(shot.Chips.Where(c => c.Platform).All(c => c.Event != null), shot.Name);
            }
        }

        [Test]
        public void AStoryFieldInAClassicFileIsRefused()
        {
            Refused(File(null, ",\"kicker\":\"Fuel bay\""), "belongs to a story file");
            Refused(File(null, ",\"chips\":[{\"text\":\"Sent\",\"tone\":\"platform\",\"event\":" + Sent + ",\"duration\":3}]"), "belongs to a story file");
        }

        [Test]
        public void ACaptionThatSpeaksForThePlatformNeedsItsRecordedEvent()
        {
            Refused(File("story", ",\"chips\":[{\"text\":\"Sent to refuel\",\"tone\":\"platform\",\"at\":1,\"duration\":3}]"), "must be tied to the recorded");
        }

        [Test]
        public void AChainRowNeedsItsRecordedEvent()
        {
            Refused(File("story", ",\"chain\":[{\"text\":\"Sent to the fuel bay\"}]"), "needs the recorded \"event\"");
            var ok = ShotFile.Parse(File("story", ",\"chain\":[{\"text\":\"Sent to the fuel bay\",\"event\":" + Sent + "}]"));
            Assert.AreEqual(1, ok.Shots[0].Chain.Count);
            Assert.IsFalse(ok.Shots[0].Chain[0].Scenario);
        }

        [Test]
        public void AnUnknownLookIsRefused() => Refused(File("cinema", ""), "is not \"classic\" or \"story\"");

        [Test]
        public void TheV2FilmFileKeepsTheStoryRulesAndOpensOnPushInsFromHighWides()
        {
            var file = ShotFile.Parse(System.IO.File.ReadAllText(Path.Combine(Tools, "sitepulse-v2-film.json")));
            Assert.IsTrue(file.Story);
            Assert.IsTrue(file.Continuous);
            foreach (var shot in file.Shots)
            {
                Assert.GreaterOrEqual(shot.Duration, 6.0, shot.Name + ": every beat is at least six seconds");
                Assert.IsTrue(shot.Chain.All(r => r.Event != null), shot.Name);
                Assert.IsTrue(shot.Chips.Where(c => c.Platform).All(c => c.Event != null), shot.Name);
            }

            // at least two push-ins that start high (40 m up or more) and end at machine height (under 10 m)
            var pushIns = file.Shots.Count(s => s.Camera.Rig == RigKind.Fixed && s.Camera.Ease == "zoom" && s.Camera.Pos[1] >= 40f && s.Camera.ToPos[1] < 10f);
            Assert.GreaterOrEqual(pushIns, 2);
            // Act 2's approval is tied to the platform's own proposal record
            Assert.IsTrue(file.Shots.SelectMany(s => s.Chain).Any(r => r.Event.Kind == "proposal" && r.Event.State == "EXECUTED"));
        }

        [Test]
        public void AProposalEventNeedsItsCommandAndState()
        {
            Refused("{\"fps\":30,\"look\":\"story\",\"shots\":[{\"name\":\"a\",\"startEvent\":{\"kind\":\"proposal\",\"device\":\"SP-HL-0003\"},\"duration\":6," + Camera + "}]}",
                "a proposal event needs");
        }

        [Test]
        public void AZoomEaseIsForAFixedCameraThatHasSomewhereToGo()
        {
            const string Head = "{\"fps\":30,\"look\":\"story\",\"shots\":[{\"name\":\"a\"," + Start + ",\"duration\":6,";
            Refused(Head + "\"camera\":{\"rig\":\"fixed\",\"ease\":\"zoom\",\"pos\":[0,50,0],\"lookAt\":[0,0,0]}}]}", "needs \"to\"");
            Refused(Head + "\"camera\":{\"rig\":\"follow\",\"target\":\"SP-HL-0006\",\"ease\":\"zoom\"}}]}", "is for a fixed camera");
            Refused(Head + "\"camera\":{\"rig\":\"fixed\",\"ease\":\"swoop\",\"pos\":[0,50,0],\"lookAt\":[0,0,0]}}]}", "is not one of smooth, zoom");
        }

        [Test]
        public void AZoomClosesTheSameShareOfTheDistanceInEveryEqualStep()
        {
            Assert.AreEqual(1f, CameraRigs.ZoomLeft(0f), 1e-5f);
            Assert.AreEqual(0f, CameraRigs.ZoomLeft(1f), 1e-5f);
            // geometric: the distance left (plus the small linear landing) shrinks by one factor per step
            float a = CameraRigs.ZoomLeft(0.2f) + 0.03f / 0.97f, b = CameraRigs.ZoomLeft(0.4f) + 0.03f / 0.97f, c = CameraRigs.ZoomLeft(0.6f) + 0.03f / 0.97f;
            Assert.AreEqual(b / a, c / b, 1e-4f);
            Assert.Less(CameraRigs.ZoomLeft(0.5f), 0.25f, "half the move closes most of the distance, as a steady zoom does");
        }
    }
}
