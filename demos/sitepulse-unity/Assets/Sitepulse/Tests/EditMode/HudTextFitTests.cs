// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Collections.Generic;
using System.IO;
using System.Linq;
using DeviceChain.Demos.Hud;
using DeviceChain.Sitepulse.Replay;
using NUnit.Framework;
using UnityEngine;
using UnityEngine.UI;

namespace DeviceChain.Sitepulse.Tests
{
    /// <summary>
    /// Every text the story HUD draws on a background stays inside its box, measured from where the glyphs are actually laid out in
    /// the HUD's own font at the 1920x1080 render size: the caption box, the top strip, the chain card's rows and the device tags. A
    /// line too long for its box wraps onto another line at the same size; it never runs past the box's edge.
    /// </summary>
    public sealed class HudTextFitTests
    {
        static string Tools => Path.GetFullPath(Path.Combine(Application.dataPath, "..", "tools", "shots"));
        const float MaxShare = 0.75f;

        RenderTexture target;
        GameObject eye;
        Camera camera;
        StoryHud hud;

        [SetUp]
        public void SetUp()
        {
            target = new RenderTexture(1920, 1080, 24);
            eye = new GameObject("HUD fit camera");
            camera = eye.AddComponent<Camera>(); camera.targetTexture = target;
            hud = new StoryHud(camera, "HUD fit test");
            Canvas.ForceUpdateCanvases();
        }

        [TearDown]
        public void TearDown()
        {
            hud.Dispose();
            Object.DestroyImmediate(eye);
            target.Release(); Object.DestroyImmediate(target);
        }

        static ShotFile Film() => ShotFile.Parse(File.ReadAllText(Path.Combine(Tools, "sitepulse-v2-film.json")));

        void AllInside(string what)
        {
            var fits = hud.TextFits();
            Assert.IsNotEmpty(fits, what + ": nothing was drawn");
            foreach (var f in fits)
                Assert.IsTrue(f.Inside, $"{what}: \"{f.Text}\" on the {f.Panel} is drawn from x {f.Glyphs.xMin:0.0} to {f.Glyphs.xMax:0.0} (y {f.Glyphs.yMin:0.0} to {f.Glyphs.yMax:0.0}), but the box with its {f.PadX} px padding runs from {f.PanelRect.xMin + f.PadX:0.0} to {f.PanelRect.xMax - f.PadX:0.0} (y {f.PanelRect.yMin:0.0} to {f.PanelRect.yMax:0.0})");
        }

        void ShowCaption(string kicker, string text)
        {
            var content = new CaptionContent(kicker, text, "", CaptionTone.Platform);
            hud.Caption.Cut();
            hud.Caption.Set(content, 0); hud.Caption.Set(content, 5);
            Canvas.ForceUpdateCanvases();
        }

        Text CaptionText => hud.Caption.Box.GetComponentsInChildren<Text>().First(t => t.name == "Caption");

        [Test]
        public void TheLongestCaptionInTheFilmFitsInsideItsBox()
        {
            var film = Film();
            var longest = film.Shots.SelectMany(s => s.Chips.Select(c => (s.Kicker ?? "", c.Text))).OrderByDescending(p => p.Text.Length).First();
            var kicker = film.Shots.Select(s => s.Kicker ?? "").OrderByDescending(k => k.Length).First();
            ShowCaption(kicker, longest.Text);
            AllInside("the film's longest caption");
            Assert.LessOrEqual(hud.Caption.Box.rect.width, MaxShare * hud.FrameSize.x + 0.5f);
            Assert.AreEqual(HudTheme.CaptionPx, CaptionText.fontSize, "the caption is drawn at the HUD's caption size");
        }

        [Test]
        public void ACaptionTooLongForOneLineWrapsInsteadOfOverflowing()
        {
            const string text = "This caption is deliberately far too long for one line of the caption box: it has to wrap onto a second line, and then a third, at the same size, and stay inside the box.";
            ShowCaption("A long kicker over a long caption", text);
            AllInside("a too-long caption");
            Assert.LessOrEqual(hud.Caption.Box.rect.width, MaxShare * hud.FrameSize.x + 0.5f, "the box stops at its maximum width");
            Assert.AreEqual(HudTheme.CaptionPx, CaptionText.fontSize, "the type is not made smaller");
            Assert.AreEqual(HorizontalWrapMode.Wrap, CaptionText.horizontalOverflow, "the caption wraps");
            var glyphs = HudUi.Drawn(CaptionText, hud.Caption.Box);
            Assert.Greater(glyphs.height, 2.2f * HudTheme.CaptionPx, "the caption takes more than one line");
        }

        [Test]
        public void TheKickerIsCentredOverTheCaptionInTheSameBox()
        {
            ShowCaption("The site", Film().Shots.SelectMany(s => s.Chips).OrderByDescending(c => c.Text.Length).First().Text);
            var kicker = hud.Caption.Box.GetComponentsInChildren<Text>().First(t => t.name == "Kicker");
            var k = HudUi.Drawn(kicker, hud.Caption.Box); var c = HudUi.Drawn(CaptionText, hud.Caption.Box);
            Assert.AreEqual(c.center.x, k.center.x, 2f, "kicker and caption share a centre");
            AllInside("kicker and caption");
        }

        [Test]
        public void TheTopStripFitsItsWordsAndWrapsALongLine()
        {
            hud.Strip.Set("RECORDED  ·  simulated quarry");
            Canvas.ForceUpdateCanvases();
            AllInside("the top strip");
            hud.Strip.Set(string.Join("  ·  ", Enumerable.Repeat("a long place name for the strip", 8)));
            Canvas.ForceUpdateCanvases();
            AllInside("a too-long top strip");
            Assert.LessOrEqual(hud.Strip.Box.rect.width, hud.FrameSize.x - 2 * HudTheme.SafeMarginPx + 0.5f);
        }

        [Test]
        public void TheChainCardRowsFitTheCardAndALongRowWraps()
        {
            var film = Film();
            var labels = film.Shots.SelectMany(s => s.Chain).Select(r => r.Text).Distinct().OrderByDescending(t => t.Length).Take(3).ToList();
            var rows = new List<ChainRow> { new ChainRow("t", labels[0], ChainRowKind.ScenarioTrigger) };
            rows.Add(new ChainRow("a", labels[1], ChainRowKind.Platform, 1));
            rows.Add(new ChainRow("b", "A deliberately long platform step that cannot fit on one row of the card", ChainRowKind.Platform, 125));
            hud.Card.Set(rows, 0); hud.Card.State.Settle(); hud.Card.Set(rows, 10);
            Canvas.ForceUpdateCanvases();
            AllInside("the chain card");
            var label = hud.Card.Box.GetComponentsInChildren<Text>().First(t => t.text.StartsWith("A deliberately"));
            Assert.AreEqual(HudTheme.RowPx, label.fontSize);
            Assert.IsFalse(label.resizeTextForBestFit, "a long row wraps rather than shrinking");
        }

        [Test]
        public void ADeviceTagFitsItsName()
        {
            eye.transform.position = new Vector3(0, 2, -20); eye.transform.LookAt(Vector3.zero);
            hud.Pins.Panels = new List<float[]>();
            var tags = new[] { new DeviceTag("a", "Truck 3"), new DeviceTag("b", "A device with a very long name indeed, far longer than a tag should be") };
            hud.Pins.Draw(new PinInput[0], 0, camera, key => key == "a" ? new PinPlace(new Vector3(-3, 3, 0), Vector3.zero) : new PinPlace(new Vector3(3, 1, 0), Vector3.zero), tags);
            Canvas.ForceUpdateCanvases();
            Assert.AreEqual(2, hud.Pins.Tags.Count(), "both tags are drawn");
            AllInside("the device tags");
        }
    }
}
