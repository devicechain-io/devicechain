// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Linq;

namespace DeviceChain.Demos.Hud
{
    /// <summary>Who is speaking in a caption: the scenario (a grey rule over the box) or the platform's record (a blue one).</summary>
    public enum CaptionTone { Scenario, Platform }

    /// <summary>What a caption box holds: a kicker in small capitals (place and subject), the caption (at most two lines) and small print under it.</summary>
    public sealed class CaptionContent
    {
        public static readonly CaptionContent Empty = new CaptionContent("", "", "", CaptionTone.Scenario);
        public CaptionContent(string kicker, string text, string note, CaptionTone tone)
        {
            Kicker = kicker ?? ""; Text = CaptionBoxState.TwoLines(text); Note = note ?? ""; Tone = tone;
        }
        public string Kicker { get; }
        public string Text { get; }
        public string Note { get; }
        public CaptionTone Tone { get; }
        public bool IsEmpty => Text.Length == 0 && Note.Length == 0;
        internal bool SameWords(CaptionContent other) => Text == other.Text && Note == other.Note;
    }

    /// <summary>
    /// The caption box's fade. A caption never swaps its words in place: the box fades out, stays away for a moment and fades back in
    /// with the new line. The clock is the caller's (a show clock for a rendered cut, a wall clock live), and the state only moves
    /// forward with it, so the same clock gives the same frames.
    /// </summary>
    public sealed class CaptionBoxState
    {
        public const double FadeOutS = 0.25, GapS = 0.15, FadeInS = 0.25;
        public const int MaxLines = 2;

        CaptionContent shown = CaptionContent.Empty, pending;
        double fadeInFromS = double.NegativeInfinity, fadeOutFromS = double.NaN;

        /// <summary>What is drawn now (the outgoing caption until its fade has finished).</summary>
        public CaptionContent Shown => shown;

        /// <summary>0 .. 1: how much of the box is there.</summary>
        public float Alpha { get; private set; }

        /// <summary>A caption is at most two lines: anything after the second is dropped rather than drawn off the box.</summary>
        public static string TwoLines(string text)
        {
            if (string.IsNullOrEmpty(text)) return "";
            var lines = text.Replace("\r", "").Split('\n');
            return lines.Length <= MaxLines ? string.Join("\n", lines) : lines[0] + "\n" + lines[1];
        }

        /// <summary>Asks for a caption (or, with empty words, for none). The same words again change nothing but the kicker and the tone.</summary>
        public void Set(CaptionContent content, double nowS)
        {
            content = content ?? CaptionContent.Empty;
            var target = pending ?? shown;
            if (target.SameWords(content))
            {
                // a kicker (a chapter tag taking its place for a moment) changes in place: the caption's words are not re-faded for it
                if (pending != null) pending = content; else shown = content;
                Tick(nowS); return;
            }
            if (shown.IsEmpty && pending == null) { shown = content; fadeInFromS = nowS; fadeOutFromS = double.NaN; }
            else
            {
                pending = content;
                if (double.IsNaN(fadeOutFromS)) fadeOutFromS = nowS;
            }
            Tick(nowS);
        }

        /// <summary>A hard cut: what was on the box goes with the shot, at once. The next caption fades in.</summary>
        public void Cut()
        {
            shown = CaptionContent.Empty; pending = null; fadeOutFromS = double.NaN; fadeInFromS = double.NegativeInfinity; Alpha = 0;
        }

        public void Tick(double nowS)
        {
            if (!double.IsNaN(fadeOutFromS))
            {
                var since = nowS - fadeOutFromS;
                if (since >= FadeOutS + GapS)
                {
                    fadeInFromS = fadeOutFromS + FadeOutS + GapS;
                    shown = pending ?? CaptionContent.Empty; pending = null; fadeOutFromS = double.NaN;
                }
                else { Alpha = (float)Math.Max(0, 1 - since / FadeOutS); return; }
            }
            Alpha = shown.IsEmpty ? 0 : (float)Math.Max(0, Math.Min(1, (nowS - fadeInFromS) / FadeInS));
        }
    }

    /// <summary>
    /// Line breaks for a caption its box is too narrow for (a tall frame). The authored break was chosen for a wide box, so the words
    /// are set again as one text: lines of about the same length, a break after a sentence or a comma where one is near, and never one
    /// word alone on a line when the words can be broken without it.
    /// </summary>
    public static class CaptionBreaks
    {
        const double Alone = 10, AfterSentence = 0.2, AfterComma = 0.12, ExtraLine = 0.05;

        /// <summary><paramref name="text"/> as it is when every line of it fits; otherwise its words, broken again. <paramref name="width"/> measures one line.</summary>
        public static string Fit(string text, double maxWidth, Func<string, double> width)
        {
            if (string.IsNullOrEmpty(text) || text.Split('\n').All(l => width(l) <= maxWidth)) return text;
            // a number keeps its sign: "40 %" is one word to the breaks
            var words = new List<string>();
            foreach (var w in text.Split(new[] { ' ', '\n' }, StringSplitOptions.RemoveEmptyEntries))
                if (w == "%" && words.Count > 0) words[words.Count - 1] += " %"; else words.Add(w);
            var lines = new Dictionary<int, KeyValuePair<string, double>>();
            KeyValuePair<string, double> Line(int from, int to)
            {
                var key = from * 1000 + to;
                if (!lines.TryGetValue(key, out var line)) { var t = string.Join(" ", words.Skip(from).Take(to - from)); lines[key] = line = new KeyValuePair<string, double>(t, width(t)); }
                return line;
            }
            int[] best = null; var bestCost = double.MaxValue; var fewest = 0;
            for (var n = 2; n <= words.Count && (fewest == 0 || n <= fewest + 1); n++)
            {
                var ends = new int[n]; ends[n - 1] = words.Count;
                void Place(int i, int from)
                {
                    if (i == n - 1)
                    {
                        if (Line(from, words.Count).Value > maxWidth) return;
                        if (fewest == 0) fewest = n;
                        var cost = Cost(ends, Line) + ExtraLine * (n - fewest);
                        if (cost < bestCost) { bestCost = cost; best = (int[])ends.Clone(); }
                        return;
                    }
                    for (var to = from + 1; to <= words.Count - (n - 1 - i) && Line(from, to).Value <= maxWidth; to++) { ends[i] = to; Place(i + 1, to); }
                }
                Place(0, 0);
            }
            // a word wider than the box: leave the text to the ordinary wrap
            if (best == null) return text;
            return string.Join("\n", best.Select((to, i) => Line(i == 0 ? 0 : best[i - 1], to).Key));
        }

        static double Cost(int[] ends, Func<int, int, KeyValuePair<string, double>> line)
        {
            var set = ends.Select((to, i) => line(i == 0 ? 0 : ends[i - 1], to)).ToArray(); var widest = set.Max(l => l.Value); var cost = 0.0;
            for (var i = 0; i < set.Length; i++)
            {
                var t = set[i].Key; cost += (1 - set[i].Value / widest) * (1 - set[i].Value / widest) / set.Length;
                if (ends[i] - (i == 0 ? 0 : ends[i - 1]) == 1) cost += Alone;
                for (var c = 0; c + 1 < t.Length; c++)
                    if (t[c + 1] == ' ') cost += t[c] == '.' || t[c] == ':' || t[c] == '?' || t[c] == '!' ? AfterSentence : t[c] == ',' ? AfterComma : 0;
            }
            return cost;
        }
    }
}
