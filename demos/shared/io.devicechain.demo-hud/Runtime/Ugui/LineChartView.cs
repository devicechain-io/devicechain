// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Collections.Generic;
using UnityEngine;
using UnityEngine.UI;

namespace DeviceChain.Demos.Hud
{
    /// <summary>Straight lines and dots in one mesh, each with a soft edge of one screen pixel. Places are in the rect's own pixels from its lower left.</summary>
    [RequireComponent(typeof(CanvasRenderer))]
    public sealed class HudLines : MaskableGraphic
    {
        struct Piece { public Vector2 A, B; public float Width; public Color Colour; }
        readonly List<Piece> pieces = new List<Piece>();
        public void Clear() { pieces.Clear(); SetVerticesDirty(); }
        public void Line(Vector2 a, Vector2 b, float width, Color colour) => pieces.Add(new Piece { A = a, B = b, Width = width, Colour = colour });
        public void Dot(Vector2 at, float width, Color colour) => Line(at, at, width, colour);

        protected override void OnPopulateMesh(VertexHelper mesh)
        {
            mesh.Clear(); var origin = rectTransform.rect.min; var soft = 1 / Mathf.Max(0.01f, canvas != null ? canvas.scaleFactor : 1);
            foreach (var p in pieces)
            {
                // a line with round ends (a dot is one of no length): an outline of twelve corners, solid inside and fading out over the soft edge
                var along = p.B - p.A; var angle = along.sqrMagnitude > 1e-6f ? Mathf.Atan2(along.y, along.x) : 0; var from = mesh.currentVertCount; var clear = p.Colour; clear.a = 0;
                const int half = 6;
                mesh.AddVert(origin + (p.A + p.B) / 2, p.Colour, Vector2.zero);
                for (var i = 0; i < 2 * half; i++)
                {
                    var end = i < half ? p.B : p.A; var turn = angle - Mathf.PI / 2 + Mathf.PI * (i < half ? i : i - 1) / (half - 1);
                    var way = new Vector2(Mathf.Cos(turn), Mathf.Sin(turn));
                    mesh.AddVert(origin + end + way * Mathf.Max(0, p.Width / 2 - soft / 2), p.Colour, Vector2.zero);
                    mesh.AddVert(origin + end + way * (p.Width / 2 + soft / 2), clear, Vector2.zero);
                }
                for (var i = 0; i < 2 * half; i++)
                {
                    int a = from + 1 + 2 * i, b = from + 1 + 2 * ((i + 1) % (2 * half));
                    mesh.AddTriangle(from, a, b); mesh.AddTriangle(a, a + 1, b + 1); mesh.AddTriangle(a, b + 1, b);
                }
            }
        }
    }

    /// <summary>
    /// The line chart: a panel in the chain card's width and scrim that shows why something happened. A title with the newest reading,
    /// the marks' labels a row each, the plot with its limit line and gaps, and the two ends of its time span. Timing and scaling are
    /// <see cref="LineChartState"/>'s; this only draws them.
    /// </summary>
    public sealed class LineChartView
    {
        public const float PadX = 16;
        const float PadTop = 14, PadBottom = 12, TitleH = 32, LegendH = 28, MarkH = 28, TimeH = 28, StackGap = 12, IconRoom = 13;
        /// <summary>The size of every small word on the chart: well over the kickers', so it is read on a phone.</summary>
        public const int SmallPx = 20;
        readonly StoryHud hud; readonly RectTransform box, plot; readonly CanvasGroup group; readonly HudLines lines;
        readonly Text title, reading, limit, gap, from, to; readonly Text[] legend = new Text[LineChart.MaxSeries], marks = new Text[LineChart.MaxMarks];
        readonly Image[] legendDots = new Image[LineChart.MaxSeries], markIcons = new Image[LineChart.MaxMarks], plates = new Image[LineChart.MaxMarks];
        public LineChartState State { get; } = new LineChartState();
        public RectTransform Box => box;
        /// <summary>The clock of the last <see cref="Set"/>.</summary>
        public double LastS { get; private set; }
        /// <summary>The corner the chart docks in. In the chain card's own corner it stands on top of the card (under it when both dock at the top).</summary>
        public CardDock Dock { get; set; } = CardDock.BottomLeft;
        /// <summary>As on the chain card: reference pixels, negative for the default.</summary>
        public float BottomPx { get; set; } = -1;
        public float WidthPx { get; set; } = -1;
        /// <summary>The height of the plot itself.</summary>
        public float PlotPx { get; set; } = 150;

        public LineChartView(StoryHud hud)
        {
            this.hud = hud;
            box = HudUi.Rect("Line chart", hud.Root.transform); group = HudUi.Group(box);
            HudUi.Stretch(HudUi.Image("Scrim", box, hud.Sprites.Rounded(), HudSprites.C(HudTheme.Scrim), true).rectTransform);
            plot = HudUi.Rect("Plot", box); lines = plot.gameObject.AddComponent<HudLines>(); lines.raycastTarget = false;
            Text Small(string name, Transform parent, HudColor colour, TextAnchor anchor) => HudUi.Text(name, parent, hud.Font, SmallPx, HudSprites.C(colour), anchor);
            title = HudUi.Text("Title", box, hud.Font, HudTheme.RowPx, HudSprites.C(HudTheme.Ink), TextAnchor.MiddleLeft);
            reading = HudUi.Text("Reading", box, hud.Font, HudTheme.RowPx, HudSprites.C(HudTheme.Ink), TextAnchor.MiddleRight, true);
            limit = Small("Limit", plot, HudTheme.Amber, TextAnchor.LowerLeft); gap = Small("Gap", plot, HudTheme.Dim, TextAnchor.MiddleCenter);
            from = Small("From", box, HudTheme.Dim, TextAnchor.MiddleLeft); to = Small("To", box, HudTheme.Dim, TextAnchor.MiddleRight);
            for (var i = 0; i < legend.Length; i++) { legendDots[i] = HudUi.Image("Legend dot " + i, box, hud.Sprites.Dot(), Colour(i)); legend[i] = Small("Legend " + i, box, HudTheme.Ink, TextAnchor.MiddleLeft); }
            for (var i = 0; i < marks.Length; i++)
            {
                plates[i] = HudUi.Image("Mark plate " + i, box, null, HudSprites.C(HudTheme.Scrim.WithAlpha(1)));
                markIcons[i] = HudUi.Image("Mark icon " + i, box, hud.Sprites.Dot(), Color.white); marks[i] = Small("Mark " + i, box, HudTheme.Ink, TextAnchor.MiddleLeft);
            }
            box.gameObject.SetActive(false);
        }
        static Color Colour(int series) => HudSprites.C(series == 0 ? HudTheme.Blue : HudTheme.Ink);
        static Color Colour(ChartMarkKind kind) => HudSprites.C(kind == ChartMarkKind.Alarm ? HudTheme.Amber : kind == ChartMarkKind.Action ? HudTheme.Blue : HudTheme.Green);
        static void Put(Component c, float x, float y, float w, float h)
            => HudUi.Pin((RectTransform)c.transform, new Vector2(0, 1), new Vector2(0, 1), new Vector2(x, -y), new Vector2(w, h));

        /// <summary>The chart as it is true now (null for none), drawn as it stands at <paramref name="nowS"/>. Set it after the chain card.</summary>
        public void Set(LineChart chart, double nowS, double? exitAtS = null)
        {
            State.Set(chart, nowS, exitAtS); LastS = nowS; var alpha = State.Alpha(nowS);
            box.gameObject.SetActive(alpha > 0.001f);
            if (!box.gameObject.activeSelf) return;
            group.alpha = alpha;
            ChainCardState.Span(Dock, hud.FrameSize.x, out var left, out var right);
            if (WidthPx > 0) { left = Dock == CardDock.BottomLeft ? HudTheme.SafeMarginPx : hud.FrameSize.x - HudTheme.SafeMarginPx - WidthPx; right = left + WidthPx; }
            float width = right - left, inner = width - 2 * PadX, y = PadTop;

            var value = HudUi.Fit(reading, chart.Reading, inner / 2).Width; Put(reading, width - PadX - value, y, value, TitleH);
            var name = HudUi.Fit(title, chart.Title, inner - value - 12); var titleH = Mathf.Max(TitleH, name.Height + 4); Put(title, PadX, y, inner - value - 12, titleH); y += titleH;
            var two = chart.Series.Count > 1; var at = PadX;
            for (var i = 0; i < legend.Length; i++)
            {
                legend[i].gameObject.SetActive(two && i < chart.Series.Count); legendDots[i].gameObject.SetActive(legend[i].gameObject.activeSelf);
                if (!legend[i].gameObject.activeSelf) continue;
                var w = HudUi.Fit(legend[i], chart.Series[i].Label, inner / 2 - 20).Width; Put(legendDots[i], at, y + 7, 12, 12); Put(legend[i], at + 18, y, w, LegendH); at += w + 42;
            }
            if (two) y += LegendH;

            var draw = State.Draw(nowS); var rows = Mathf.Max(chart.MarkRows, draw.Marks.Count); var plotTop = y + rows * MarkH + 6;
            Put(plot, PadX, plotTop, inner, PlotPx); lines.Clear();
            Vector2 P(float x, float v) => new Vector2(x * inner, 4 + v * (PlotPx - 8));
            lines.Line(new Vector2(0, 0), new Vector2(inner, 0), 1.5f, HudSprites.C(HudTheme.Line, 1.6f));
            // a gap is a pale band that says what it is, and is gone when its readings are in
            var widest = new ChartSpan();
            foreach (var g in draw.Gaps)
            {
                if (g.X1 - g.X0 > widest.X1 - widest.X0) widest = g;
                for (var x = g.X0 * inner + 3; x < g.X1 * inner - 2; x += 7) lines.Line(new Vector2(x, 2), new Vector2(x, PlotPx), 1.5f, HudSprites.C(HudTheme.Dim, 0.2f));
            }
            var gapW = HudUi.Fit(gap, chart.GapLabel, inner).Width; gap.gameObject.SetActive(chart.GapLabel.Length > 0 && (widest.X1 - widest.X0) * inner > gapW + 8);
            if (gap.gameObject.activeSelf) HudUi.Pin(gap.rectTransform, Vector2.zero, new Vector2(0.5f, 1), new Vector2((widest.X0 + widest.X1) / 2 * inner, PlotPx - 2), new Vector2(gapW, 26));
            limit.gameObject.SetActive(draw.LimitY.HasValue && chart.LimitLabel.Length > 0);
            if (draw.LimitY.HasValue)
            {
                var h = P(0, draw.LimitY.Value).y; for (var x = 0f; x < inner; x += 14) lines.Line(new Vector2(x, h), new Vector2(Mathf.Min(inner, x + 8), h), 2, HudSprites.C(HudTheme.Amber));
                if (limit.gameObject.activeSelf) HudUi.Pin(limit.rectTransform, Vector2.zero, Vector2.zero, new Vector2(0, h + 3), new Vector2(HudUi.Fit(limit, chart.LimitLabel, inner).Width, 26));
            }
            var xs = new List<float>(); var widths = new List<float>();
            for (var i = 0; i < draw.Marks.Count; i++) { xs.Add(draw.Marks[i].X * inner); widths.Add(HudUi.Fit(marks[i], draw.Marks[i].Mark.Label, inner - IconRoom).Width); }
            var lefts = LineChartState.LabelLefts(xs, widths, inner, IconRoom);
            for (var i = 0; i < marks.Length; i++)
            {
                var shown = i < draw.Marks.Count; marks[i].gameObject.SetActive(shown); markIcons[i].gameObject.SetActive(shown); plates[i].gameObject.SetActive(shown);
                if (!shown) continue;
                var m = draw.Marks[i]; var colour = Colour(m.Mark.Kind); colour.a *= m.Alpha; var top = y + i * MarkH;
                lines.Line(new Vector2(xs[i], 0), new Vector2(xs[i], PlotPx + plotTop - top - MarkH / 2), 2, colour);
                Put(plates[i], PadX + lefts[i] - 5, top + 2, widths[i] + 10, MarkH - 4); Put(markIcons[i], PadX + LineChartState.IconX(xs[i], lefts[i], widths[i], IconRoom) - 7, top + MarkH / 2 - 7, 14, 14); Put(marks[i], PadX + lefts[i], top, widths[i], MarkH);
                markIcons[i].color = colour; var ink = HudSprites.C(HudTheme.Ink, m.Alpha); marks[i].color = ink; plates[i].color = HudSprites.C(HudTheme.Scrim.WithAlpha(m.Alpha));
            }
            foreach (var s in draw.Strokes) { var c = Colour(s.Series); c.a *= s.Alpha; lines.Line(P(s.X0, s.Y0), P(s.X1, s.Y1), 3.5f + 3.5f * s.Fresh, c); }
            foreach (var d in draw.Dots) { var c = Colour(d.Series); c.a *= d.Alpha; lines.Dot(P(d.X, d.Y), 9, c); }

            y = plotTop + PlotPx + 2;
            Put(from, PadX, y, HudUi.Fit(from, chart.FromLabel, inner / 2).Width, TimeH); var toW = HudUi.Fit(to, chart.ToLabel, inner / 2).Width; Put(to, width - PadX - toW, y, toW, TimeH);
            var height = y + TimeH + PadBottom;
            var card = hud.Card.Box.gameObject.activeSelf && hud.Card.Dock == Dock ? hud.Card.Box.sizeDelta.y + StackGap : 0;
            if (Dock == CardDock.TopRight) HudUi.Pin(box, new Vector2(0, 1), new Vector2(0, 1), new Vector2(left, -(TopStripView.BottomPx + 22 + card)), new Vector2(width, height));
            else HudUi.Pin(box, Vector2.zero, Vector2.zero, new Vector2(left, (BottomPx >= 0 ? BottomPx : ChainCardState.BottomMarginPx(hud.FrameSize.y)) + card), new Vector2(width, height));
        }
    }
}
