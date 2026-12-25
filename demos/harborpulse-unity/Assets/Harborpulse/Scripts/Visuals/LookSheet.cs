// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Text;
using DeviceChain.Harborpulse.Model.Director;
using UnityEngine;

namespace DeviceChain.Harborpulse.Visuals
{
    /// <summary>
    /// Fixed views of a recorded day, for comparing two builds of the scene: the same instants, the same cameras, no HUD. Each line of
    /// the sheet is <c>name simHour pose</c>, where the pose is one of the storyboard's names or an eye in <c>-hp-eye</c>'s form. A view is
    /// held for a number of frames with the vertical sync off; the real time of each frame is measured, and the last one is written as a PNG.
    /// </summary>
    public sealed class LookSheet
    {
        public const int SettleFrames = 60, MeasuredFrames = 300;
        /// <summary>The recorded seconds a held frame advances: water, rain and rotation move as they do in a render.</summary>
        public const double StepS = 1 / 30.0;

        public sealed class View
        {
            public string Name; public double Sim, WallS; public CameraPose Pose;
            public readonly List<double> Ms = new List<double>();
        }

        readonly System.Diagnostics.Stopwatch watch = new System.Diagnostics.Stopwatch();
        public IReadOnlyList<View> Views { get; }
        public int Index { get; private set; }
        public int Frame { get; private set; } = -1;
        public View Current => Index < Views.Count ? Views[Index] : null;
        /// <summary>The held view's first frame: the observed model has to be led in for its instant.</summary>
        public bool Opens => Frame == 0;
        public bool Captures => Frame == SettleFrames + MeasuredFrames;
        public double WallS => Current.WallS + Frame * StepS;

        LookSheet(IReadOnlyList<View> views) { Views = views; }

        public static LookSheet Parse(string text, RecordedDay day, Func<string, CameraPose> pose)
        {
            var views = new List<View>();
            foreach (var line in text.Split('\n').Select(l => l.Trim()).Where(l => l.Length > 0 && l[0] != '#'))
            {
                var parts = line.Split((char[])null, StringSplitOptions.RemoveEmptyEntries);
                if (parts.Length != 3 || !double.TryParse(parts[1], NumberStyles.Float, CultureInfo.InvariantCulture, out var sim))
                    throw new FormatException("a look sheet's line is: name simHour pose; this is not: " + line);
                if (parts[0].IndexOfAny(Path.GetInvalidFileNameChars()) >= 0 || views.Any(v => v.Name == parts[0])) throw new FormatException("a view needs a file name of its own: " + parts[0]);
                views.Add(new View { Name = parts[0], Sim = sim, WallS = WallAt(day, sim), Pose = parts[2].StartsWith("pose:", StringComparison.Ordinal) ? pose(parts[2]) : CameraMath.ParsePose(parts[2]) });
            }
            if (views.Count == 0) throw new FormatException("the look sheet has no view");
            return new LookSheet(views);
        }

        static double WallAt(RecordedDay day, double sim)
        {
            if (sim < day.SimAt(0) || sim > day.SimAt(day.EndS)) throw new FormatException("the recording does not reach hour " + sim.ToString(CultureInfo.InvariantCulture));
            double lo = 0, hi = day.EndS;
            for (var i = 0; i < 48; i++) { var mid = (lo + hi) / 2; if (day.SimAt(mid) < sim) lo = mid; else hi = mid; }
            return hi;
        }

        /// <summary>Moves to the next frame; false when every view has been held.</summary>
        public bool Advance()
        {
            if (Current == null) return false;
            if (Frame > SettleFrames && !Captures) Current.Ms.Add(watch.Elapsed.TotalMilliseconds);
            if (Captures) { Index++; Frame = -1; }
            watch.Restart(); Frame++;
            return Current != null;
        }

        /// <summary>The frame times of every view, as measured on this machine.</summary>
        public string Json()
        {
            string N(double v) => v.ToString("0.00", CultureInfo.InvariantCulture);
            var sb = new StringBuilder("[\n");
            for (var i = 0; i < Views.Count; i++)
            {
                var v = Views[i]; var ms = v.Ms.OrderBy(x => x).ToArray();
                sb.Append("  {\"view\":\"").Append(v.Name).Append("\",\"sim\":").Append(N(v.Sim)).Append(",\"frames\":").Append(ms.Length)
                    .Append(",\"meanMs\":").Append(N(ms.Average())).Append(",\"medianMs\":").Append(N(ms[ms.Length / 2])).Append(",\"p95Ms\":").Append(N(ms[ms.Length * 95 / 100])).Append('}')
                    .Append(i + 1 < Views.Count ? ",\n" : "\n");
            }
            return sb.Append("]\n").ToString();
        }
    }
}
