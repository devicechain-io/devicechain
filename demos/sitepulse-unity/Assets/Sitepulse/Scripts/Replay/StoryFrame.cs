// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;
using System.Linq;
using DeviceChain.Demos.Hud;
using DeviceChain.Sitepulse.Domain;
using DeviceChain.Sitepulse.Visuals;
using UnityEngine;

namespace DeviceChain.Sitepulse.Replay
{
    /// <summary>
    /// The story look of an offline render (<c>"look": "story"</c>): the shared demo HUD drawn last, over the finished frame, fed from
    /// the shot file and the recording. The caption is the shot's chip that is up now; the chain card holds the rows whose recorded event
    /// has happened, each platform row with the recorded seconds since the row above it; a pin stands on every recorded machine with an
    /// active alarm in the recording at this second, in the recorded severity. Nothing here is typed in by hand except the words.
    /// </summary>
    public sealed class StoryFrame : IDisposable
    {
        readonly StoryHud hud;
        readonly ReplaySession session;
        readonly IReadOnlyDictionary<string, MachineRig> rigs;
        readonly string place;
        readonly List<AlarmFact> alarms = new List<AlarmFact>();
        readonly List<PinInput> pins = new List<PinInput>();
        readonly List<ChainRow> rows = new List<ChainRow>();
        bool settleNext;

        public StoryFrame(Camera camera, ReplaySession session, IReadOnlyDictionary<string, MachineRig> rigs, string place)
        {
            hud = new StoryHud(camera, "Sitepulse story HUD");
            this.session = session;
            this.rigs = rigs;
            this.place = place;
        }

        public StoryHud Hud => hud;

        /// <summary>A hard cut: the old caption goes with the shot, and what was already true is simply there.</summary>
        public void Cut()
        {
            hud.Caption.Cut();
            hud.Pins.Settle();
            settleNext = true;
        }

        /// <param name="p">The shot.</param>
        /// <param name="t">Seconds into the shot.</param>
        /// <param name="nowS">The presentation clock (rendered seconds since the first frame), which every fade runs on.</param>
        public void Draw(PlannedShot p, double t, double nowS, Camera camera)
        {
            var shot = p.Shot;
            hud.Strip.Set(TopStrip.Text("recorded", place, null, null));

            var caption = CaptionContent.Empty;
            for (var i = 0; i < p.Chips.Count; i++)
            {
                var c = p.Chips[i];
                if (t >= c.From && t < c.Until)
                {
                    caption = new CaptionContent(shot.Kicker ?? "", c.Text, "", p.ChipPlatform[i] ? CaptionTone.Platform : CaptionTone.Scenario);
                    break;
                }
            }

            hud.Caption.Set(caption, nowS);

            rows.Clear();
            var now = session.Time;
            double? last = null;
            var n = 0;
            foreach (var (row, at) in p.Chain)
            {
                n++;
                if (at > now + 1e-6) break;
                var cue = row.Scenario || last == null ? (double?)null : Math.Max(0.0, at - last.Value);
                rows.Add(new ChainRow(shot.Name + "/" + n, row.Text, row.Scenario ? ChainRowKind.ScenarioTrigger : ChainRowKind.Platform, cue));
                last = at;
            }

            hud.Card.Set(rows, nowS);
            if (settleNext)
            {
                hud.Card.State.Settle();
                settleNext = false;
            }

            pins.Clear();
            if (shot.Pins)
            {
                foreach (var id in rigs.Keys)
                {
                    var token = session.Header.TokenOf(id);
                    var facts = token != null ? session.State.FactsOf(token) : null;
                    if (facts == null) continue;
                    alarms.Clear();
                    facts.ActiveAlarms(alarms);
                    if (alarms.Count == 0) continue;
                    var worst = alarms.Select(a => AlarmPins.Severity(a.Severity)).Max();
                    pins.Add(new PinInput(id, worst, alarms.Count));
                }
            }

            var panels = hud.Panels();
            hud.Pins.Panels = panels.Select(q => new[] { q.Pixels.xMin / camera.pixelWidth, q.Pixels.yMin / camera.pixelHeight, q.Pixels.xMax / camera.pixelWidth, q.Pixels.yMax / camera.pixelHeight }).ToArray();
            var tags = shot.Tags.Select(kv => new DeviceTag(kv.Key, kv.Value)).ToList();
            hud.Pins.Draw(pins, nowS, camera, PlaceOf, tags);
        }

        PinPlace? PlaceOf(string id)
        {
            if (!rigs.TryGetValue(id, out var rig) || rig == null) return null;
            var has = false;
            var b = new Bounds();
            foreach (var r in rig.GetComponentsInChildren<Renderer>())
            {
                if (!r.enabled || r is ParticleSystemRenderer) continue;
                if (!has) { b = r.bounds; has = true; }
                else b.Encapsulate(r.bounds);
            }

            if (!has) return null;
            var top = new Vector3(b.center.x, b.max.y, b.center.z);
            var ground = new Vector3(b.center.x, b.min.y, b.center.z);
            return new PinPlace(top, ground);
        }

        /// <summary>Every string on screen, for the render's text audit.</summary>
        public IEnumerable<string> DrawnText() => hud.DrawnText();

        /// <summary>The file, beside a shot's frames, that holds one <see cref="HudRecord"/> line per frame.</summary>
        public const string HudRecordFile = "hud.ndjson";

        /// <summary>
        /// One frame's HUD as JSON: each text drawn on a background, with the box it sits in and where its glyphs are, in the box's own
        /// reference pixels (rect = [xMin, yMin, xMax, yMax]). The frame check reads it: no text may be wider than its box less padding.
        /// </summary>
        public string HudRecord(int frame)
        {
            var b = new System.Text.StringBuilder("{\"frame\":").Append(frame.ToString(CultureInfo.InvariantCulture)).Append(",\"texts\":[");
            var first = true;
            foreach (var f in hud.TextFits())
            {
                if (!first) b.Append(','); first = false;
                b.Append("{\"panel\":").Append(Json(f.Panel)).Append(",\"text\":").Append(Json(f.Text))
                 .Append(",\"box\":").Append(Box4(f.PanelRect)).Append(",\"glyphs\":").Append(Box4(f.Glyphs))
                 .Append(",\"padX\":").Append(f.PadX.ToString("0.##", CultureInfo.InvariantCulture)).Append('}');
            }
            return b.Append("]}").ToString();
        }

        static string Box4(UnityEngine.Rect r) => "[" + string.Join(",", new[] { r.xMin, r.yMin, r.xMax, r.yMax }.Select(v => v.ToString("0.##", CultureInfo.InvariantCulture))) + "]";

        static string Json(string s)
        {
            var b = new System.Text.StringBuilder("\"");
            foreach (var ch in s ?? "")
            {
                if (ch == '"' || ch == '\\') b.Append('\\').Append(ch);
                else if (ch < ' ') b.Append("\\u").Append(((int)ch).ToString("x4", CultureInfo.InvariantCulture));
                else b.Append(ch);
            }
            return b.Append('"').ToString();
        }

        public void Dispose() => hud.Dispose();
    }
}
