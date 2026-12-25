// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Linq;
using DeviceChain.Demos.Hud;
using DeviceChain.Towerpulse.Model;
using DeviceChain.Towerpulse.Story;
using UnityEngine;

namespace DeviceChain.Towerpulse.Visuals
{
    /// <summary>Hands the room's graph to the shared line chart. The same chart object is passed again while only the clock has moved, which is what the shared state asks for.</summary>
    public sealed class GraphFeed
    {
        string stamp;
        LineChart chart;

        public LineChart At(StoryApp story, string device, double simS)
        {
            var view = RoomGraph.Compose(device, story.Readings, story.Alarms, story.Commands, story.Witness, story.App.ComfortLimitC, simS);
            if (view == null) { stamp = null; chart = null; return null; }
            var now = view.Device + "|" + view.FromS + "|" + view.Points.Count + "|" + view.Points[view.Points.Count - 1].MeasuredS + "|" + view.LimitC + "|" + string.Join(",", view.Marks.Select(m => m.Id + m.AtS));
            if (now != stamp) { stamp = now; chart = Chart(view, story.App.ReadingEveryS); }
            chart.NowS = simS;
            return chart;
        }

        static LineChart Chart(RoomGraphView v, double everyS)
        {
            return new LineChart
            {
                Id = v.Device, Title = v.Title, Reading = v.Reading, FromS = v.FromS, ToS = v.ToS, FromLabel = v.FromLabel, ToLabel = v.ToLabel,
                MinValue = RoomGraph.MinC, MaxValue = RoomGraph.MaxC, Limit = double.IsNaN(v.LimitC) ? (double?)null : v.LimitC, LimitLabel = v.LimitLabel,
                GapS = RoomGraph.GapReadings * everyS, GapLabel = RoomGraph.GapLabel,
                Series = new[] { new ChartSeries("temperature", "", v.Points.Select(p => new ChartPoint(p.MeasuredS, p.Value)).ToArray()) },
                Marks = v.Marks.Select(m => new ChartMark(m.Id, m.Label, m.Kind == GraphMarkKind.Alarm ? ChartMarkKind.Alarm : m.Kind == GraphMarkKind.Action ? ChartMarkKind.Action : ChartMarkKind.Cleared, m.AtS)).ToArray(),
            };
        }
    }

    /// <summary>
    /// The hot room's graph beside the live app's own cards: while the camera is on that room (a shot with the "graph" card) or roams free. It is the
    /// shared demo chart, so it looks the same in every demo. A story render draws its own (<see cref="StoryLook"/>), and this one is then hidden.
    /// </summary>
    [DefaultExecutionOrder(210)]
    public sealed class RoomGraphPanel : MonoBehaviour
    {
        /// <summary>Above the classic caption card, which ends 96 of 900 above the frame's edge.</summary>
        const float BottomPx = 128;
        readonly GraphFeed feed = new GraphFeed();
        StoryApp story;
        StoryHud hud;

        public void Bind(StoryApp owner) { story = owner; }

        void LateUpdate()
        {
            if (story == null || story.Problem != null || story.App == null || story.App.Plane == null) return;
            var shot = story.Director != null ? story.Director.Current : null;
            bool want = !story.Ui.Hidden && (shot == null || shot.Cards.Contains("graph"));
            if (hud == null)
            {
                if (!want) return;
                hud = new StoryHud(story.Director.Camera, "Towerpulse room graph");
                hud.Chart.BottomPx = BottomPx;
                // the parts this panel does not use are set empty once: a part never set is drawn as it was built
                hud.Strip.Set(""); hud.Caption.Set(CaptionContent.Empty, 0);
            }
            hud.Chart.Set(want ? feed.At(story, OfflinePreview.ByLayout(story.App.Plane, BuildingLayout.HotZone).ExternalId, story.App.Plane.Model.TimeS) : null, Time.unscaledTimeAsDouble);
        }

        void OnDestroy() { hud?.Dispose(); }
    }
}
