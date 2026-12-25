// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Linq;
using DeviceChain.Demos.Hud;
using DeviceChain.Towerpulse.Story;
using UnityEngine;

namespace DeviceChain.Towerpulse.Visuals
{
    /// <summary>
    /// The story look of an offline render (<c>"look": "story"</c> in the take plan): the shared demo HUD drawn over the finished frame, fed from the plan
    /// and the replayed boards. What it draws is <see cref="StoryBinding.Compose"/>'s: the caption once its recorded fact is on the boards, the chain rows
    /// whose facts are, each with the cue the plan measured from the platform's own times, and a pin on the shot's room while the platform's alarm on it
    /// stands (the HUD turns a cleared one into a tick). The top strip says RECORDED, the place, the model clock and, on a shot that follows a cut in the
    /// clock, how much later it is. Every fade runs on show seconds, so the same plan and recording give the same frames.
    /// </summary>
    public sealed class StoryLook : IDisposable
    {
        readonly StoryHud hud;
        readonly Camera camera;
        readonly StoryApp story;
        readonly ShotList plan;
        readonly List<ChainRow> rows = new List<ChainRow>();
        readonly List<PinInput> pins = new List<PinInput>();
        readonly HashSet<string> drawn = new HashSet<string>(StringComparer.Ordinal);
        readonly GraphFeed graph = new GraphFeed();
        readonly bool preview;
        readonly string badge;
        Shot current;

        /// <summary>What the strip says over a picture with no platform behind it.</summary>
        public const string PreviewBadge = "Offline preview";

        /// <param name="preview">An offline picture: the stand-in's facts count, and the strip says OFFLINE PREVIEW instead of RECORDED on every frame.</param>
        public StoryLook(Camera camera, StoryApp story, ShotList plan, bool preview = false)
        {
            this.preview = preview;
            badge = preview ? PreviewBadge : "recorded";
            this.camera = camera;
            this.story = story;
            this.plan = plan;
            hud = new StoryHud(camera, "Towerpulse story HUD");
        }

        public StoryHud Hud => hud;
        /// <summary>The strip's line on the last frame drawn.</summary>
        public string Strip { get; private set; } = "";

        /// <summary>Draws the HUD for show time <paramref name="showS"/> with the boards replayed to model time <paramref name="simS"/>.</summary>
        public void Draw(double showS, double simS)
        {
            var shot = plan.At(showS);
            bool cut = shot != current;
            current = shot;
            if (cut)
            {
                // a hard cut: the old caption goes with the shot, and what was already true is simply there (no fade for what the viewer did not see happen)
                hud.Caption.Cut();
                hud.Pins.Settle();
            }

            var view = StoryBinding.Compose(plan, showS, story.Commands, story.Alarms, simS, preview);
            Strip = TopStrip.Text(badge, view.Place, view.Clock, shot != null ? TopStrip.Rate(shot.Rate) : "", view.StripChip);
            hud.Strip.Set(Strip);

            var caption = view.Caption.Length == 0
                ? CaptionContent.Empty
                : new CaptionContent(view.Kicker, view.Caption, "", view.CaptionTone == StoryTone.Platform ? CaptionTone.Platform : CaptionTone.Scenario);
            hud.Caption.Set(caption, showS);

            rows.Clear();
            // offline no row is the platform's, whatever the plan calls it: the card must not head it PLATFORM RECORD
            foreach (var r in view.Rows)
                rows.Add(new ChainRow(r.Id, r.Text, preview || r.Kind == StoryTone.Scenario ? ChainRowKind.ScenarioTrigger : ChainRowKind.Platform,
                    double.IsNaN(r.CueS) ? (double?)null : r.CueS));
            double? exitAt = double.IsNaN(view.CardExitAtS) ? (double?)null : view.CardExitAtS;
            if (cut)
            {
                hud.Card.State.Set(rows, showS, exitAt);
                hud.Card.State.Settle();
            }
            // the graph and the chain tell one story, so they stand together, the graph on the card, clear of the building on the left;
            // a tall frame has no room for a card in a third of its width, so there both take the width
            bool tall = hud.FrameSize.x < hud.FrameSize.y;
            hud.Card.WidthPx = hud.Chart.WidthPx = tall ? hud.FrameSize.x - 2 * HudTheme.SafeMarginPx : -1;
            hud.Chart.Dock = hud.Card.Dock;
            hud.Card.Set(rows, showS, exitAt);
            hud.Chart.Set(shot != null ? graph.At(story, shot.Graph, simS) : null, showS, exitAt);

            pins.Clear();
            var alarm = ActiveAlarm(view.PinDevice);
            if (alarm != null) pins.Add(new PinInput(alarm.Device, AlarmPins.Severity(alarm.Severity), 1));
            hud.Pins.Panels = hud.Panels().Select(p => new[] { p.Pixels.xMin / camera.pixelWidth, p.Pixels.yMin / camera.pixelHeight, p.Pixels.xMax / camera.pixelWidth, p.Pixels.yMax / camera.pixelHeight }).ToArray();
            hud.Pins.Draw(pins, showS, camera, PlaceOf);

            foreach (var text in hud.DrawnText()) drawn.Add(text);
        }

        /// <summary>The platform's active alarm on the device, or null: the pin is the record's, never the device's or a preview's.</summary>
        AlarmFact ActiveAlarm(string device)
        {
            if (string.IsNullOrEmpty(device)) return null;
            for (int i = story.Alarms.Facts.Count - 1; i >= 0; i--)
            {
                var a = story.Alarms.Facts[i];
                if (a.Device == device && a.Source == (preview ? FactSource.Preview : FactSource.Platform)) return a.Active ? a : null;
            }
            return null;
        }

        /// <summary>A room's pin stands at its anchor (the model's own Anchor_ node in the room), over a floor's height of the room.</summary>
        PinPlace? PlaceOf(string device)
        {
            var dev = story.App != null && story.App.Plane != null ? story.App.Plane.Find(device) : null;
            if (dev == null || story.View == null || !story.View.TryAnchor(dev.LayoutId, out var top)) return null;
            return new PinPlace(top, top + Vector3.down * 2.8f);
        }

        /// <summary>Every string on screen now, for the frame's hud.ndjson line.</summary>
        public IEnumerable<string> DrawnText() => hud.DrawnText();

        /// <summary>Every string drawn on any frame so far, for the render's text audit.</summary>
        public IEnumerable<string> AllDrawn() => drawn.OrderBy(s => s, StringComparer.Ordinal);

        public List<StoryHud.Panel> Panels() => hud.Panels();

        public void Dispose() => hud.Dispose();
    }
}
