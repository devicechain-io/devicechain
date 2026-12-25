// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using DeviceChain.Demos.Platform;
using DeviceChain.Towerpulse.Story;
using UnityEngine;

namespace DeviceChain.Towerpulse.Visuals
{
    /// <summary>
    /// Pictures of the campus itself, for judging the art: no recording, no platform and no cards. It runs the offline plane (<c>-tp-offline</c>) to each shot's
    /// hour and either writes frames or measures frame time there. The plan is a shot file whose shots carry a model-clock span, so two builds can be compared
    /// from the same cameras at the same moment of the same seeded day.
    ///
    ///   Towerpulse.exe -tp-offline -tp-look PLAN.json -tp-out DIR [-tp-look-mode stills|clip|bench] [-tp-fps 30]
    ///
    /// stills: the first frame of every shot, DIR/ID.png. clip: every frame, DIR/ID/frame_000001.jpg. bench: each camera held for its shot's length with vertical
    /// sync off, one line of <see cref="FrameStats"/> a shot in the log. Nothing here may be shown as a record of what a platform did: offline, there is none.
    /// </summary>
    public sealed class LookRenderer : MonoBehaviour
    {
        public const string LookFlag = "-tp-look", ModeFlag = "-tp-look-mode";
        /// <summary>The hour the day is rehearsed from: early enough that the meeting's heat has a morning behind it.</summary>
        public const double RehearseFromHour = 13.5;
        const int SettleFrames = 4;
        const float BenchWarmupS = 2f;

        /// <summary>True when the command line asks for a look render.</summary>
        public static bool Requested { get { return Array.IndexOf(Environment.GetCommandLineArgs(), LookFlag) >= 0; } }

        StoryApp story;

        void Start()
        {
            story = GetComponent<StoryApp>();
            if (story != null && story.App != null) story.App.Frozen = true;
            StartCoroutine(Run());
        }

        static string Arg(string flag)
        {
            var v = CommandLineArgs.Get(Environment.GetCommandLineArgs(), flag, out var err);
            if (err != null) throw new InvalidOperationException(err);
            return v;
        }

        IEnumerator Run()
        {
            yield return null;
            string failure = null, outDir = null, mode = null;
            ShotList plan = null;
            int fps = 30;
            try
            {
                outDir = Arg(TakeRenderer.OutFlag);
                mode = Arg(ModeFlag) ?? "stills";
                var fpsText = Arg(TakeRenderer.FpsFlag);
                if (outDir == null) throw new InvalidOperationException(TakeRenderer.OutFlag + " is required");
                if (mode != "stills" && mode != "clip" && mode != "bench") throw new InvalidOperationException(ModeFlag + " must be stills, clip or bench, not \"" + mode + "\"");
                if (fpsText != null && (!int.TryParse(fpsText, NumberStyles.Integer, CultureInfo.InvariantCulture, out fps) || fps < 1 || fps > 120)) throw new InvalidOperationException(TakeRenderer.FpsFlag + " must be 1 to 120");
                if (story == null || story.Problem != null) throw new InvalidOperationException("the story could not start: " + (story == null ? "no StoryApp" : story.Problem));
                if (!story.App.Offline || story.App.ReplaySource != null) throw new InvalidOperationException("a look render is of the offline plane: pass -tp-offline, and no recording");
                var res = ShotFile.Parse(File.ReadAllText(Arg(LookFlag)));
                if (!res.Ok) throw new InvalidOperationException("the look plan is not valid: " + res.Report());
                plan = res.List;
                foreach (var s in plan.Shots)
                    if (!s.HasModel || s.ModelFromHour <= RehearseFromHour) throw new InvalidOperationException("shot " + s.Id + " must say what time it covers, after " + RehearseFromHour.ToString("0.##", CultureInfo.InvariantCulture) + " h");
                Directory.CreateDirectory(outDir);
            }
            catch (Exception e) { failure = e.Message; }
            if (failure != null) { Debug.LogError("[towerpulse] look: " + failure); Application.Quit(2); yield break; }

            story.Ui.Hidden = true;
            foreach (var canvas in FindObjectsByType<Canvas>(FindObjectsInactive.Exclude)) canvas.enabled = false;
            story.Director.UseShots(plan);
            // a story plan is drawn with the shared HUD, which says OFFLINE PREVIEW on every frame: for judging the words and the graph, never as a record
            var look = plan.Story && mode != "bench" ? new StoryLook(story.Director.Camera, story, plan, true) : null;
            if (mode == "bench")
            {
                QualitySettings.vSyncCount = 0;
                Application.targetFrameRate = -1;
            }
            else Time.captureFramerate = fps;

            foreach (var shot in plan.Shots)
            {
                story.Rehearse(RehearseFromHour, shot.ModelFromHour);
                story.Director.Seek(shot.StartS);
                for (int i = 0; i < SettleFrames; i++) yield return null;

                if (mode == "bench")
                {
                    float from = Time.realtimeSinceStartup;
                    var frames = new List<double>();
                    while (Time.realtimeSinceStartup - from < BenchWarmupS + shot.DurationS)
                    {
                        yield return null;
                        if (Time.realtimeSinceStartup - from >= BenchWarmupS) frames.Add(Time.unscaledDeltaTime * 1000.0);
                    }
                    Debug.Log("[towerpulse] look bench: " + shot.Id + " " + Screen.width + "x" + Screen.height + ": " + FrameStats.Of(frames));
                    continue;
                }

                int count = mode == "stills" ? 1 : Mathf.Max(1, Mathf.RoundToInt((float)(shot.DurationS * fps)));
                var dir = mode == "stills" ? outDir : Path.Combine(outDir, shot.Id);
                Directory.CreateDirectory(dir);
                for (int i = 0; i < count; i++)
                {
                    double showS = shot.StartS + (double)i / fps;
                    double behind = plan.ModelAt(showS) - story.App.Plane.Model.TimeS;
                    if (behind > 0) story.App.AdvanceOffline(behind / story.App.Plane.Clock.Speed);
                    story.Director.Seek(showS);
                    if (look != null)
                    {
                        story.StepPreview();
                        look.Draw(showS, story.App.Plane.Model.TimeS);
                    }
                    yield return new WaitForEndOfFrame();
                    var tex = ScreenCapture.CaptureScreenshotAsTexture();
                    var bytes = mode == "stills" ? tex.EncodeToPNG() : tex.EncodeToJPG(95);
                    Destroy(tex);
                    File.WriteAllBytes(mode == "stills" ? Path.Combine(dir, shot.Id + ".png") : Path.Combine(dir, "frame_" + (i + 1).ToString("000000", CultureInfo.InvariantCulture) + ".jpg"), bytes);
                    yield return null;
                }
                Debug.Log("[towerpulse] look: " + shot.Id + ": " + count + " frame(s)");
            }
            if (look != null) { Debug.Log("[towerpulse] look: text drawn: " + string.Join(" | ", look.AllDrawn())); look.Dispose(); }
            Debug.Log("[towerpulse] look: done, " + plan.Shots.Count + " shots in " + outDir);
            Application.Quit(0);
        }
    }
}
