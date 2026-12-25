// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;

namespace DeviceChain.Towerpulse.Story
{
    public enum FactKindSelector { Alarm, Command, Reading }

    /// <summary>
    /// The recorded fact a story caption or chain row waits for. A story shot never shows a claim on a timer: the caption or the row is drawn
    /// only once the replayed boards hold the fact it names.
    ///
    ///   { "k": "alarm",   "dev": "...", "key": "...", "state": "raised|active|cleared" }   raised holds from the raise on, also after a clear;
    ///                                                                                      active only while the alarm stands; cleared from the clear on
    ///   { "k": "command", "dev": "...", "key": "...", "status": "SENT|SUCCESSFUL" }        the PLATFORM said so (SUCCESSFUL also stands for SENT)
    ///   { "k": "reading", "dev": "...", "key": "...", "atHour": 14.2 }                     the reading the device sent at that model hour
    /// </summary>
    public sealed class FactSelector
    {
        public const string Raised = "raised", Active = "active", Cleared = "cleared";
        public const string Sent = "SENT", Successful = "SUCCESSFUL";

        public FactKindSelector Kind;
        public string Device = "";
        public string Key = "";
        /// <summary>Alarm selectors: raised, active or cleared.</summary>
        public string State = "";
        /// <summary>Command selectors: SENT or SUCCESSFUL.</summary>
        public string Status = "";
        /// <summary>Reading selectors: the model hour of the reading.</summary>
        public double AtHour = double.NaN;

        public override string ToString()
        {
            switch (Kind)
            {
                case FactKindSelector.Alarm: return "alarm " + Device + " " + Key + " " + State;
                case FactKindSelector.Command: return "command " + Device + " " + Key + " " + Status;
                default: return "reading " + Device + " " + Key + " at " + AtHour.ToString("0.######", CultureInfo.InvariantCulture);
            }
        }
    }

    public enum StoryTone { Scenario, Platform }

    /// <summary>One row of a story shot's chain card: the words, whose claim it is, the fact it waits for, and the recorded seconds since the row above.</summary>
    public sealed class ChainLine
    {
        public string Id = "";
        public string Text = "";
        public StoryTone Kind;
        public FactSelector Fact;
        /// <summary>The recorded gap since the row above it (from the platform's own times), or NaN for none.</summary>
        public double CueS = double.NaN;
    }

    /// <summary>What the story look draws at one frame, before any of it is turned into pixels: the strip's parts, the caption, the card's rows and the pin.</summary>
    public sealed class StoryView
    {
        public string Place = "";
        public string Clock = "";
        public string StripChip = "";
        public string Kicker = "";
        /// <summary>Empty when no caption stands: its fact has not happened yet, or the shot's HUD has gone out.</summary>
        public string Caption = "";
        public StoryTone CaptionTone;
        public readonly List<ChainLine> Rows = new List<ChainLine>();
        /// <summary>Show seconds at which the card starts its exit fade, or NaN while it stays.</summary>
        public double CardExitAtS = double.NaN;
        /// <summary>The device whose alarm the pin follows, or empty for none.</summary>
        public string PinDevice = "";

        /// <summary>Every string the view would put on screen, in drawing order.</summary>
        public IEnumerable<string> Strings()
        {
            if (Kicker.Length > 0 && Caption.Length > 0) yield return Kicker;
            if (Caption.Length > 0) yield return Caption;
            foreach (var r in Rows) yield return r.Text;
        }
    }

    public static class StoryBinding
    {
        /// <summary>
        /// True when the boards hold the fact at model time <paramref name="simS"/>. Only the platform's word counts for an alarm or a command, unless
        /// <paramref name="preview"/> asks for the offline stand-in's: an offline picture, which says on every frame that it is one.
        /// </summary>
        public static bool Holds(FactSelector sel, CommandBoard commands, AlarmBoard alarms, double simS, bool preview = false)
        {
            var witness = preview ? FactSource.Preview : FactSource.Platform;
            if (sel == null) return true;
            switch (sel.Kind)
            {
                case FactKindSelector.Alarm:
                {
                    if (alarms == null) return false;
                    AlarmFact latest = null;
                    bool raised = false, cleared = false;
                    foreach (var a in alarms.Facts)
                    {
                        if (a.Device != sel.Device || a.Key != sel.Key || a.Source != witness || a.RaisedAtS > simS + 1e-6) continue;
                        latest = a;
                        raised = true;
                        if (!a.Active && a.ClearedAtS <= simS + 1e-6) cleared = true;
                    }
                    switch (sel.State)
                    {
                        case FactSelector.Raised: return raised;
                        case FactSelector.Active: return latest != null && (latest.Active || latest.ClearedAtS > simS + 1e-6);
                        case FactSelector.Cleared: return cleared;
                        default: return false;
                    }
                }
                case FactKindSelector.Command:
                {
                    if (commands == null) return false;
                    foreach (var c in commands.Cards)
                    {
                        if (c.Device != sel.Device || c.Name != sel.Key) continue;
                        double at;
                        if (preview)
                        {
                            var stage = sel.Status == FactSelector.Sent ? CardStage.Delivered : CardStage.Done;
                            if (c.Has(stage) && c.AtS(stage) <= simS + 1e-6) return true;
                            continue;
                        }
                        if (c.PlatformSaid(FactSelector.Successful, out at) && at <= simS + 1e-6) return true;
                        if (sel.Status == FactSelector.Sent && c.PlatformSaid(FactSelector.Sent, out at) && at <= simS + 1e-6) return true;
                    }
                    return false;
                }
                default:
                    return !double.IsNaN(sel.AtHour) && simS + 1e-6 >= sel.AtHour * 3600.0;
            }
        }

        /// <summary>
        /// The engineer's words a viewer's cut never shows: run ids, the replay banner, rule and command keys, device ids, raw status words, hex ids.
        /// The same list as tools/take/take_plan.py and frame_check.py.
        /// </summary>
        public static readonly string[] EngineerWords = { "run-", "REPLAY", "as recorded", "zone-hot", "boost-cooling", "TP-", "device (simulated)", "SENT", "SUCCESSFUL", "hex:" };

        /// <summary>The first engineer's word in <paramref name="text"/> (see <see cref="EngineerWords"/>, plus any run of eight or more hex digits), or null when there is none.</summary>
        public static string EngineerWord(string text)
        {
            if (string.IsNullOrEmpty(text)) return null;
            foreach (var w in EngineerWords) if (text.IndexOf(w, StringComparison.Ordinal) >= 0) return w;
            int run = 0;
            for (int i = 0; i < text.Length; i++)
            {
                char ch = text[i];
                bool hex = (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f');
                run = hex ? run + 1 : 0;
                if (run >= 8) return text.Substring(i - 7, 8);
            }
            return null;
        }

        /// <summary>"14:12" for a model time in seconds of the day.</summary>
        public static string HourMinute(double simS)
        {
            if (double.IsNaN(simS)) return "";
            var m = (long)Math.Floor(simS / 60.0);
            m = ((m % 1440) + 1440) % 1440;
            return (m / 60).ToString("00", CultureInfo.InvariantCulture) + ":" + (m % 60).ToString("00", CultureInfo.InvariantCulture);
        }

        /// <summary>
        /// The story look's content at show time <paramref name="showS"/> of a story plan, with the boards replayed to model time <paramref name="simS"/>.
        /// Nothing here is invented: the words are the plan's, and each is shown only once the recorded fact it names is on the boards.
        /// </summary>
        public static StoryView Compose(ShotList plan, double showS, CommandBoard commands, AlarmBoard alarms, double simS, bool preview = false)
        {
            var view = new StoryView { Place = plan != null ? plan.Place ?? "" : "", Clock = HourMinute(simS) };
            var shot = plan != null ? plan.At(showS) : null;
            if (shot == null) return view;
            double t = showS - shot.StartS;
            bool gone = !double.IsNaN(shot.HudExitS) && t >= shot.HudExitS - 1e-9;
            view.StripChip = shot.StripChip ?? "";
            view.PinDevice = shot.Pin ?? "";
            if (!gone && !string.IsNullOrEmpty(shot.Caption) && Holds(shot.CaptionFact, commands, alarms, simS, preview))
            {
                view.Caption = shot.Caption;
                view.Kicker = shot.Kicker ?? "";
                view.CaptionTone = shot.CaptionTone;
            }
            foreach (var row in shot.Chain)
                if (Holds(row.Fact, commands, alarms, simS, preview)) view.Rows.Add(row);
            if (!double.IsNaN(shot.HudExitS)) view.CardExitAtS = shot.StartS + shot.HudExitS;
            return view;
        }
    }
}
