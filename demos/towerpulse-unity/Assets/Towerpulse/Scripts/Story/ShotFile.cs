// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;

namespace DeviceChain.Towerpulse.Story
{
    /// <summary>A camera pose: where it stands, what it looks at, and its vertical field of view in degrees.</summary>
    public readonly struct CameraPose
    {
        public CameraPose(double px, double py, double pz, double lx, double ly, double lz, double fov)
        {
            Px = px; Py = py; Pz = pz; Lx = lx; Ly = ly; Lz = lz; Fov = fov;
        }

        public double Px { get; }
        public double Py { get; }
        public double Pz { get; }
        public double Lx { get; }
        public double Ly { get; }
        public double Lz { get; }
        public double Fov { get; }

        public static CameraPose Lerp(CameraPose a, CameraPose b, double t)
        {
            return new CameraPose(
                a.Px + (b.Px - a.Px) * t, a.Py + (b.Py - a.Py) * t, a.Pz + (b.Pz - a.Pz) * t,
                a.Lx + (b.Lx - a.Lx) * t, a.Ly + (b.Ly - a.Ly) * t, a.Lz + (b.Lz - a.Lz) * t,
                a.Fov + (b.Fov - a.Fov) * t);
        }
    }

    /// <summary>One beat of the storyboard: a camera move over a span of show time, and the cards that stand in the frame while it plays.</summary>
    public sealed class Shot
    {
        public string Id;
        /// <summary>The line of the storyboard this shot serves.</summary>
        public string Beat;
        public string Caption;
        public double StartS;
        public double DurationS;
        public CameraPose From;
        public CameraPose To;
        public bool Smooth;
        public List<string> Cards = new List<string>();
        /// <summary>Take plans only: which recorded run (its label ends with this, "A" or "B") the shot is filmed from; null in the live shot file.</summary>
        public string Run;
        /// <summary>Take plans only: the model-clock span the shot covers, in hours of the day; NaN when the shot does not say (the clock then runs as it runs).</summary>
        public double ModelFromHour = double.NaN, ModelToHour = double.NaN;

        // ---- the story look (a plan with "look": "story" only; see ShotFile)

        /// <summary>The small line above the caption, in capitals on screen.</summary>
        public string Kicker;
        public StoryTone CaptionTone = StoryTone.Scenario;
        /// <summary>The recorded fact the caption waits for; null when it stands from the first frame (a scenario caption only).</summary>
        public FactSelector CaptionFact;
        /// <summary>The chain card's rows, each shown once its fact is on the boards.</summary>
        public List<ChainLine> Chain = new List<ChainLine>();
        /// <summary>The device whose alarm the teardrop pin follows (it turns into a tick when the alarm clears).</summary>
        public string Pin;
        /// <summary>The device whose temperature graph stands in the frame, or null for none.</summary>
        public string Graph;
        /// <summary>A chip for the top strip, for example "11 min later" on a shot that follows a cut in the clock.</summary>
        public string StripChip;
        /// <summary>Seconds into the shot at which the caption and the card go out (so a loop's seam dissolves into a clean frame); NaN for never.</summary>
        public double HudExitS = double.NaN;

        public double EndS { get { return StartS + DurationS; } }
        public bool HasModel { get { return !double.IsNaN(ModelFromHour); } }
        /// <summary>Model seconds that pass per show second: 1 is real time, above it is a jump that must be labelled.</summary>
        public double Rate { get { return HasModel ? (ModelToHour - ModelFromHour) * 3600.0 / DurationS : double.NaN; } }
    }

    public sealed class ShotList
    {
        public const int Version = 1;
        /// <summary>The cards a shot may show, by the name the shot file gives them.</summary>
        public static readonly string[] KnownCards = { "zone", "alarm", "command", "chiller", "graph" };

        /// <summary>
        /// -tp-loop: play the storyboard again from the top each time it ends. A live run is an hour long and the platform's alarm and command arrive minutes in, long after the
        /// 90-second storyboard has ended on its pull-back (which shows no card), so without it a live run never shows the cards it is observing. Off by default; a take is unaffected.
        /// </summary>
        public const string LoopFlag = "-tp-loop";
        public static bool LoopRequested(string[] commandLineArgs) { return commandLineArgs != null && Array.IndexOf(commandLineArgs, LoopFlag) >= 0; }

        public List<Shot> Shots = new List<Shot>();

        /// <summary>"look": "story": the shared demo HUD over the frame (caption, chain card, pin, top strip) instead of the classic cards.</summary>
        public bool Story;
        /// <summary>Story plans: the place the top strip names.</summary>
        public string Place = "";

        public double TotalS { get { return Shots.Count == 0 ? 0 : Shots[Shots.Count - 1].EndS; } }

        /// <summary>The shot playing at a show time (the last one's final frame is held past the end), or null before the first.</summary>
        public Shot At(double showS)
        {
            if (Shots.Count == 0 || showS < Shots[0].StartS) return null;
            for (int i = 0; i < Shots.Count; i++) if (showS < Shots[i].EndS) return showS >= Shots[i].StartS ? Shots[i] : Shots[i > 0 ? i - 1 : 0];
            return Shots[Shots.Count - 1];
        }

        /// <summary>The model time, in seconds of the day, a shot with its own clock shows at a show time (linear, never eased); NaN when the shot has none.</summary>
        public double ModelAt(double showS)
        {
            var shot = At(showS);
            if (shot == null || !shot.HasModel) return double.NaN;
            double t = (showS - shot.StartS) / shot.DurationS;
            if (t < 0) t = 0;
            if (t > 1) t = 1;
            return (shot.ModelFromHour + (shot.ModelToHour - shot.ModelFromHour) * t) * 3600.0;
        }

        /// <summary>The camera at a show time: inside a shot, its eased move; in a gap, the previous shot's final pose (it never jumps).</summary>
        public bool TryPose(double showS, out CameraPose pose, out Shot shot)
        {
            shot = At(showS);
            if (shot == null) { pose = default; return false; }
            double t = (showS - shot.StartS) / shot.DurationS;
            if (t < 0) t = 0;
            if (t > 1) t = 1;
            if (shot.Smooth) t = t * t * (3 - 2 * t);
            pose = CameraPose.Lerp(shot.From, shot.To, t);
            return true;
        }
    }

    /// <summary>
    /// The shot file: JSON, version 1, one array of shots. It is read strictly. Every field that is present must be of the right type, every unknown key
    /// is an error (a misspelled key must not quietly mean "default"), and the whole file is checked before any of it is used.
    ///
    ///   { "version": 1, "shots": [ { "id": "...", "beat": "...", "caption": "...", "startS": 0, "durationS": 8,
    ///       "ease": "smooth|linear", "cards": ["zone"], "from": POSE, "to": POSE } ] }
    ///   POSE = { "pos": [x, y, z], "look": [x, y, z], "fov": 40 }
    ///
    /// A take plan may set <c>"look": "story"</c> (and <c>"place"</c>), and each of its shots may then carry the story fields: <c>kicker</c>,
    /// <c>captionTone</c> (scenario|platform), <c>captionFact</c>, <c>chain</c> (at most four rows of { id, text, kind, fact, cueS }), <c>pin</c>,
    /// <c>graph</c> (the room whose temperature graph is drawn), <c>stripChip</c> and <c>hudExitS</c>. A fact is a <see cref="FactSelector"/>. A story field in a classic file, a platform caption or row with
    /// no recorded fact to wait for, a fifth row, or a story shot under four seconds is an error.
    /// </summary>
    public static class ShotFile
    {
        public const double MinFov = 10, MaxFov = 100, MaxShowSeconds = 600;
        public const string LookClassic = "classic", LookStory = "story";
        public const int MaxKicker = 48, MaxStoryCaption = 90, MaxRowText = 40, MaxStripChip = 24, MaxPlace = 40, MaxCaptionLines = 2;
        /// <summary>A story beat shorter than this cannot carry a caption a viewer can read.</summary>
        public const double MinStoryShotS = 4;

        public sealed class Result
        {
            public ShotList List;
            public readonly List<string> Errors = new List<string>();
            public bool Ok { get { return Errors.Count == 0 && List != null; } }
            public string Report() { return string.Join("; ", Errors); }
        }

        static readonly HashSet<string> RootKeys = new HashSet<string> { "version", "shots", "note", "look", "place" };
        static readonly HashSet<string> ShotKeys = new HashSet<string> { "id", "beat", "caption", "startS", "durationS", "ease", "cards", "from", "to", "run", "modelFromHour", "modelToHour",
            "kicker", "captionTone", "captionFact", "chain", "pin", "graph", "stripChip", "hudExitS" };
        static readonly string[] StoryShotKeys = { "kicker", "captionTone", "captionFact", "chain", "pin", "graph", "stripChip", "hudExitS" };
        static readonly HashSet<string> RowKeys = new HashSet<string> { "id", "text", "kind", "fact", "cueS" };
        static readonly HashSet<string> FactKeys = new HashSet<string> { "k", "dev", "key", "state", "status", "atHour" };
        static readonly HashSet<string> PoseKeys = new HashSet<string> { "pos", "look", "fov" };

        public static Result Parse(string json)
        {
            var res = new Result();
            object root;
            try { root = MiniJson.Parse(json); }
            catch (MiniJson.ParseException e) { res.Errors.Add("not valid JSON: " + e.Message); return res; }

            if (!(root is Dictionary<string, object> obj)) { res.Errors.Add("the shot file must be a JSON object"); return res; }
            Unknown(obj, RootKeys, "the file", res);
            if (!obj.TryGetValue("version", out var v) || !(v is double dv) || dv != ShotList.Version)
                res.Errors.Add("\"version\" must be " + ShotList.Version);
            if (!obj.TryGetValue("shots", out var s) || !(s is List<object> shots)) { res.Errors.Add("\"shots\" must be an array"); return res; }
            if (shots.Count == 0) res.Errors.Add("\"shots\" is empty: there is nothing to play");

            var list = new ShotList();
            var look = Str(obj, "look", "the file", res, false);
            if (look == LookStory) list.Story = true;
            else if (look != null && look != LookClassic) res.Errors.Add("\"look\" must be \"" + LookClassic + "\" or \"" + LookStory + "\", not \"" + look + "\"");
            var place = Str(obj, "place", "the file", res, false);
            if (place != null)
            {
                if (!list.Story) res.Errors.Add("\"place\" belongs to a story plan (\"look\": \"story\")");
                else if (place.Length > MaxPlace) res.Errors.Add("\"place\" is over " + MaxPlace + " characters");
                list.Place = place;
            }
            var ids = new HashSet<string>(StringComparer.Ordinal);
            for (int i = 0; i < shots.Count; i++)
            {
                string where = "shot " + i;
                if (!(shots[i] is Dictionary<string, object> so)) { res.Errors.Add(where + " must be an object"); continue; }
                var shot = ReadShot(so, where, res, list.Story);
                if (shot == null) continue;
                where = "shot \"" + shot.Id + "\"";
                if (!ids.Add(shot.Id)) res.Errors.Add(where + ": the id is used twice");
                if (list.Shots.Count > 0)
                {
                    var prev = list.Shots[list.Shots.Count - 1];
                    if (shot.StartS < prev.EndS - 1e-9) res.Errors.Add(where + ": starts at " + Fmt(shot.StartS) + " s, before \"" + prev.Id + "\" ends at " + Fmt(prev.EndS) + " s");
                }
                list.Shots.Add(shot);
            }
            if (list.TotalS > MaxShowSeconds) res.Errors.Add("the shots run " + Fmt(list.TotalS) + " s, over the " + MaxShowSeconds + " s limit");
            res.List = list;
            return res;
        }

        static Shot ReadShot(Dictionary<string, object> o, string where, Result res, bool story)
        {
            int before = res.Errors.Count;
            Unknown(o, ShotKeys, where, res);
            var shot = new Shot();
            shot.Id = Str(o, "id", where, res, true);
            if (!string.IsNullOrEmpty(shot.Id)) where = "shot \"" + shot.Id + "\"";
            shot.Beat = Str(o, "beat", where, res, false);
            shot.Caption = Str(o, "caption", where, res, false);
            shot.StartS = Num(o, "startS", where, res);
            shot.DurationS = Num(o, "durationS", where, res);
            if (!double.IsNaN(shot.StartS) && shot.StartS < 0) res.Errors.Add(where + ": \"startS\" must not be negative");
            if (!double.IsNaN(shot.DurationS) && shot.DurationS <= 0) res.Errors.Add(where + ": \"durationS\" must be greater than zero");

            var ease = Str(o, "ease", where, res, false);
            if (ease == null || ease == "smooth") shot.Smooth = true;
            else if (ease == "linear") shot.Smooth = false;
            else res.Errors.Add(where + ": \"ease\" must be \"smooth\" or \"linear\", not \"" + ease + "\"");

            if (o.TryGetValue("cards", out var c))
            {
                if (!(c is List<object> cl)) res.Errors.Add(where + ": \"cards\" must be an array");
                else
                    foreach (var item in cl)
                    {
                        var name = item as string;
                        if (name == null || Array.IndexOf(ShotList.KnownCards, name) < 0)
                            res.Errors.Add(where + ": unknown card " + (name == null ? "(not a string)" : "\"" + name + "\"") + "; known: " + string.Join(", ", ShotList.KnownCards));
                        else if (shot.Cards.Contains(name)) res.Errors.Add(where + ": card \"" + name + "\" is listed twice");
                        else shot.Cards.Add(name);
                    }
            }

            shot.Run = Str(o, "run", where, res, false);
            bool hasFrom = o.ContainsKey("modelFromHour"), hasTo = o.ContainsKey("modelToHour");
            if (hasFrom != hasTo) res.Errors.Add(where + ": \"modelFromHour\" and \"modelToHour\" go together");
            else if (hasFrom)
            {
                shot.ModelFromHour = Num(o, "modelFromHour", where, res);
                shot.ModelToHour = Num(o, "modelToHour", where, res);
                if (!double.IsNaN(shot.ModelFromHour) && !double.IsNaN(shot.ModelToHour))
                {
                    if (shot.ModelFromHour < 0 || shot.ModelToHour > 24) res.Errors.Add(where + ": the model hours must be within 0 to 24");
                    if (shot.ModelToHour < shot.ModelFromHour) res.Errors.Add(where + ": the model clock cannot run backwards");
                    // a caption that names a time of day must be true of the clock the viewer reads beside it
                    foreach (var h in new[] { shot.ModelFromHour, shot.ModelToHour })
                        if (!StoryText.CaptionAgrees(shot.Caption, h))
                            res.Errors.Add(where + ": the caption says \"" + StoryText.ClaimedDayPart(shot.Caption) + "\" but the clock reads " + Model.TimeClock.Format(h * 3600.0));
                }
            }

            shot.From = Pose(o, "from", where, res);
            shot.To = Pose(o, "to", where, res);
            if (story) ReadStory(o, shot, where, res);
            else
                foreach (var k in StoryShotKeys)
                    if (o.ContainsKey(k)) res.Errors.Add(where + ": \"" + k + "\" is a story field, and the file is not a story plan (\"look\": \"story\")");
            return res.Errors.Count == before ? shot : null;
        }

        static void ReadStory(Dictionary<string, object> o, Shot shot, string where, Result res)
        {
            if (!double.IsNaN(shot.DurationS) && shot.DurationS < MinStoryShotS) res.Errors.Add(where + ": a story shot runs at least " + MinStoryShotS + " s, not " + Fmt(shot.DurationS));
            if (shot.Caption != null)
            {
                if (shot.Caption.Length > MaxStoryCaption) res.Errors.Add(where + ": the caption is over " + MaxStoryCaption + " characters");
                if (shot.Caption.Split('\n').Length > MaxCaptionLines) res.Errors.Add(where + ": the caption is over " + MaxCaptionLines + " lines");
            }
            shot.Kicker = Str(o, "kicker", where, res, false);
            if (shot.Kicker != null && shot.Kicker.Length > MaxKicker) res.Errors.Add(where + ": the kicker is over " + MaxKicker + " characters");
            var tone = Str(o, "captionTone", where, res, false);
            if (tone != null && !TryTone(tone, out shot.CaptionTone)) res.Errors.Add(where + ": \"captionTone\" must be \"scenario\" or \"platform\", not \"" + tone + "\"");
            if (o.TryGetValue("captionFact", out var cf)) shot.CaptionFact = Fact(cf, where + " \"captionFact\"", res);
            if (shot.CaptionTone == StoryTone.Platform && shot.CaptionFact == null)
                res.Errors.Add(where + ": a platform caption must name the recorded fact it waits for (\"captionFact\")");
            if (shot.CaptionTone == StoryTone.Platform && shot.CaptionFact != null && shot.CaptionFact.Kind == FactKindSelector.Reading)
                res.Errors.Add(where + ": a platform caption must wait for the platform's record (an alarm or a command), not a device reading");
            shot.Pin = Str(o, "pin", where, res, false);
            shot.Graph = Str(o, "graph", where, res, false);
            shot.StripChip = Str(o, "stripChip", where, res, false);
            if (shot.StripChip != null && shot.StripChip.Length > MaxStripChip) res.Errors.Add(where + ": \"stripChip\" is over " + MaxStripChip + " characters");
            if (o.ContainsKey("hudExitS"))
            {
                shot.HudExitS = Num(o, "hudExitS", where, res);
                if (!double.IsNaN(shot.HudExitS) && !double.IsNaN(shot.DurationS) && (shot.HudExitS <= 0 || shot.HudExitS > shot.DurationS))
                    res.Errors.Add(where + ": \"hudExitS\" must be within the shot (0 to " + Fmt(shot.DurationS) + " s)");
            }
            if (!o.TryGetValue("chain", out var c)) return;
            if (!(c is List<object> rows)) { res.Errors.Add(where + ": \"chain\" must be an array"); return; }
            if (rows.Count > MaxRows) res.Errors.Add(where + ": the chain has " + rows.Count + " rows; a card holds at most " + MaxRows);
            var ids = new HashSet<string>(StringComparer.Ordinal);
            for (int i = 0; i < rows.Count; i++)
            {
                string w = where + " chain row " + i;
                if (!(rows[i] is Dictionary<string, object> ro)) { res.Errors.Add(w + " must be an object"); continue; }
                Unknown(ro, RowKeys, w, res);
                var line = new ChainLine { Id = Str(ro, "id", w, res, true) ?? "", Text = Str(ro, "text", w, res, true) ?? "" };
                if (line.Id.Length > 0 && !ids.Add(line.Id)) res.Errors.Add(w + ": the id \"" + line.Id + "\" is used twice");
                if (line.Text.Length > MaxRowText) res.Errors.Add(w + ": the text is over " + MaxRowText + " characters");
                var kind = Str(ro, "kind", w, res, true);
                if (kind != null && !TryTone(kind, out line.Kind)) res.Errors.Add(w + ": \"kind\" must be \"scenario\" or \"platform\", not \"" + kind + "\"");
                if (!ro.TryGetValue("fact", out var rf)) res.Errors.Add(w + ": \"fact\" is required: a row is shown when its recorded fact is, never on a timer");
                else line.Fact = Fact(rf, w + " \"fact\"", res);
                if (line.Kind == StoryTone.Platform && line.Fact != null && line.Fact.Kind == FactKindSelector.Reading)
                    res.Errors.Add(w + ": a platform row must wait for the platform's record (an alarm or a command), not a device reading");
                if (ro.ContainsKey("cueS"))
                {
                    line.CueS = Num(ro, "cueS", w, res);
                    if (!double.IsNaN(line.CueS) && line.CueS < 0) res.Errors.Add(w + ": \"cueS\" must not be negative");
                }
                shot.Chain.Add(line);
            }
        }

        /// <summary>A chain card holds at most this many rows (the shared HUD's own limit).</summary>
        public const int MaxRows = 4;

        static bool TryTone(string s, out StoryTone tone)
        {
            tone = StoryTone.Scenario;
            if (s == "scenario") return true;
            if (s == "platform") { tone = StoryTone.Platform; return true; }
            return false;
        }

        static FactSelector Fact(object value, string where, Result res)
        {
            if (!(value is Dictionary<string, object> o)) { res.Errors.Add(where + " must be an object"); return null; }
            int before = res.Errors.Count;
            Unknown(o, FactKeys, where, res);
            var f = new FactSelector { Device = Str(o, "dev", where, res, true) ?? "", Key = Str(o, "key", where, res, true) ?? "" };
            var k = Str(o, "k", where, res, true);
            bool state = o.ContainsKey("state"), status = o.ContainsKey("status"), at = o.ContainsKey("atHour");
            switch (k)
            {
                case "alarm":
                    f.Kind = FactKindSelector.Alarm;
                    f.State = Str(o, "state", where, res, true);
                    if (f.State != null && f.State != FactSelector.Raised && f.State != FactSelector.Active && f.State != FactSelector.Cleared)
                        res.Errors.Add(where + ": an alarm's \"state\" must be raised, active or cleared, not \"" + f.State + "\"");
                    if (status || at) res.Errors.Add(where + ": an alarm fact takes \"state\", not \"status\" or \"atHour\"");
                    break;
                case "command":
                    f.Kind = FactKindSelector.Command;
                    f.Status = Str(o, "status", where, res, true);
                    if (f.Status != null && f.Status != FactSelector.Sent && f.Status != FactSelector.Successful)
                        res.Errors.Add(where + ": a command's \"status\" must be SENT or SUCCESSFUL, not \"" + f.Status + "\"");
                    if (state || at) res.Errors.Add(where + ": a command fact takes \"status\", not \"state\" or \"atHour\"");
                    break;
                case "reading":
                    f.Kind = FactKindSelector.Reading;
                    f.AtHour = Num(o, "atHour", where, res);
                    if (!double.IsNaN(f.AtHour) && (f.AtHour < 0 || f.AtHour > 24)) res.Errors.Add(where + ": \"atHour\" must be within 0 to 24");
                    if (state || status) res.Errors.Add(where + ": a reading fact takes \"atHour\", not \"state\" or \"status\"");
                    break;
                case null:
                    break;
                default:
                    res.Errors.Add(where + ": \"k\" must be alarm, command or reading, not \"" + k + "\"");
                    break;
            }
            return res.Errors.Count == before ? f : null;
        }

        static CameraPose Pose(Dictionary<string, object> o, string key, string where, Result res)
        {
            string w = where + " \"" + key + "\"";
            if (!o.TryGetValue(key, out var p) || !(p is Dictionary<string, object> po)) { res.Errors.Add(w + " must be an object"); return default; }
            Unknown(po, PoseKeys, w, res);
            var pos = Vec(po, "pos", w, res);
            var look = Vec(po, "look", w, res);
            double fov = Num(po, "fov", w, res);
            if (!double.IsNaN(fov) && (fov < MinFov || fov > MaxFov)) res.Errors.Add(w + ": \"fov\" must be between " + MinFov + " and " + MaxFov + " degrees");
            if (pos != null && look != null && Math.Abs(pos[0] - look[0]) < 1e-9 && Math.Abs(pos[1] - look[1]) < 1e-9 && Math.Abs(pos[2] - look[2]) < 1e-9)
                res.Errors.Add(w + ": the camera looks at its own position");
            if (pos == null || look == null) return default;
            return new CameraPose(pos[0], pos[1], pos[2], look[0], look[1], look[2], fov);
        }

        static double[] Vec(Dictionary<string, object> o, string key, string where, Result res)
        {
            if (!o.TryGetValue(key, out var v) || !(v is List<object> l) || l.Count != 3) { res.Errors.Add(where + ": \"" + key + "\" must be three numbers"); return null; }
            var d = new double[3];
            for (int i = 0; i < 3; i++)
            {
                if (!(l[i] is double x)) { res.Errors.Add(where + ": \"" + key + "\" must be three numbers"); return null; }
                d[i] = x;
            }
            return d;
        }

        static double Num(Dictionary<string, object> o, string key, string where, Result res)
        {
            if (!o.TryGetValue(key, out var v) || !(v is double d)) { res.Errors.Add(where + ": \"" + key + "\" must be a number"); return double.NaN; }
            return d;
        }

        static string Str(Dictionary<string, object> o, string key, string where, Result res, bool required)
        {
            if (!o.TryGetValue(key, out var v))
            {
                if (required) res.Errors.Add(where + ": \"" + key + "\" is required");
                return null;
            }
            if (!(v is string s) || (required && s.Length == 0)) { res.Errors.Add(where + ": \"" + key + "\" must be a" + (required ? " non-empty" : "") + " string"); return null; }
            return s;
        }

        static void Unknown(Dictionary<string, object> o, HashSet<string> known, string where, Result res)
        {
            foreach (var k in o.Keys) if (!known.Contains(k)) res.Errors.Add(where + ": unknown key \"" + k + "\"");
        }

        static string Fmt(double d) { return d.ToString("0.###", CultureInfo.InvariantCulture); }
    }
}
