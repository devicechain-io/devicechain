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
    }
}
