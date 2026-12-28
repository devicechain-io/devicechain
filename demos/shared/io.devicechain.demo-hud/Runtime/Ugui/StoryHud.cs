// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using UnityEngine;
using UnityEngine.UI;

namespace DeviceChain.Demos.Hud
{
    /// <summary>Small builders the views share, so every element is made the same way: no raycasts, the built-in font, one scrim.</summary>
    public static class HudUi
    {
        public static RectTransform Rect(string name, Transform parent)
        {
            var go = new GameObject(name, typeof(RectTransform)); go.transform.SetParent(parent, false);
            return (RectTransform)go.transform;
        }
        /// <summary>Pins a rect to one point of its parent: the anchor and the pivot are that point, the offset is in reference pixels.</summary>
        public static void Pin(RectTransform rect, Vector2 anchor, Vector2 pivot, Vector2 offset, Vector2 size)
        {
            rect.anchorMin = rect.anchorMax = anchor; rect.pivot = pivot; rect.anchoredPosition = offset; rect.sizeDelta = size;
        }
        public static Image Image(string name, Transform parent, Sprite sprite, Color colour, bool sliced = false)
        {
            var image = Rect(name, parent).gameObject.AddComponent<Image>();
            image.sprite = sprite; image.color = colour; image.raycastTarget = false; image.type = sliced ? UnityEngine.UI.Image.Type.Sliced : UnityEngine.UI.Image.Type.Simple;
            return image;
        }
        public static Text Text(string name, Transform parent, Font font, int size, Color colour, TextAnchor anchor, bool bold = false)
        {
            var text = Rect(name, parent).gameObject.AddComponent<Text>();
            text.font = font; text.fontSize = size; text.color = colour; text.alignment = anchor; text.fontStyle = bold ? FontStyle.Bold : FontStyle.Normal;
            text.horizontalOverflow = HorizontalWrapMode.Overflow; text.verticalOverflow = VerticalWrapMode.Overflow;
            text.supportRichText = false; text.raycastTarget = false; text.lineSpacing = 1.05f;
            return text;
        }
        public static CanvasGroup Group(Component c)
        {
            var group = c.gameObject.AddComponent<CanvasGroup>(); group.interactable = false; group.blocksRaycasts = false; return group;
        }
        public static void Stretch(RectTransform rect)
        {
            rect.anchorMin = Vector2.zero; rect.anchorMax = Vector2.one; rect.offsetMin = rect.offsetMax = Vector2.zero;
        }
        /// <summary>The width <paramref name="value"/> takes on ONE line in this text's own font, size and style, in reference pixels: measured by the text generator, never estimated.</summary>
        public static float Width(Text text, string value)
        {
            text.text = value ?? ""; if (string.IsNullOrEmpty(value)) return 0;
            var wrap = text.horizontalOverflow; text.horizontalOverflow = HorizontalWrapMode.Overflow;
            var width = text.preferredWidth; text.horizontalOverflow = wrap; return width;
        }

        /// <summary>What a text needs once laid out in at most a given width: the widest line, the height, and how many lines.</summary>
        public struct Fitted { public float Width, Height; public int Lines; }

        /// <summary>
        /// Lays <paramref name="value"/> out in at most <paramref name="maxWidth"/> reference pixels, at the text's own size: on one line
        /// when it fits, WRAPPED onto more lines when it does not. The type is never made smaller and the words are never drawn past
        /// the width. Leaves the text set to the value and its wrap mode set to match; the caller sizes the text's rect to the result.
        /// </summary>
        public static Fitted Fit(Text text, string value, float maxWidth)
        {
            text.resizeTextForBestFit = false;
            var oneLine = Width(text, value);
            if (oneLine <= 0) return new Fitted();
            // the layout width can be narrower than the ink (a glyph's bearings reach past its advance): take whichever is wider
            text.horizontalOverflow = HorizontalWrapMode.Overflow;
            var probe = new TextGenerator(); var unbounded = text.GetGenerationSettings(new Vector2(100000, 0)); unbounded.generateOutOfBounds = true;
            probe.Populate(text.text, unbounded);
            oneLine = Mathf.Max(oneLine, Glyphs(probe, text.pixelsPerUnit).width);
            var fits = oneLine <= maxWidth;
            text.horizontalOverflow = fits ? HorizontalWrapMode.Overflow : HorizontalWrapMode.Wrap;
            // two pixels of slack: a centred line snaps to whole pixels, so ink exactly as wide as its rect can land a pixel past one edge
            var width = fits ? Mathf.Ceil(oneLine) + 2 : maxWidth;
            var gen = text.cachedTextGeneratorForLayout;
            var settings = text.GetGenerationSettings(new Vector2(width, 0)); settings.generateOutOfBounds = true;
            gen.Populate(text.text, settings);
            var lines = Mathf.Max(1, gen.lineCount);
            // a wrapped text keeps the full width it was wrapped at: laid out again any narrower, its lines could break differently
            var widest = width;
            return new Fitted { Width = widest, Height = gen.GetPreferredHeight(text.text, settings) / text.pixelsPerUnit, Lines = lines };
        }

        static UnityEngine.Rect Glyphs(TextGenerator gen, float pixelsPerUnit)
        {
            var verts = gen.verts; if (verts.Count == 0) return UnityEngine.Rect.zero;
            float x0 = float.MaxValue, y0 = float.MaxValue, x1 = float.MinValue, y1 = float.MinValue;
            // the generator's last quad is an end-of-text marker of zero size; every glyph quad is drawn
            for (var i = 0; i < verts.Count; i++) { var p = verts[i].position; x0 = Mathf.Min(x0, p.x); x1 = Mathf.Max(x1, p.x); y0 = Mathf.Min(y0, p.y); y1 = Mathf.Max(y1, p.y); }
            return UnityEngine.Rect.MinMaxRect(x0 / pixelsPerUnit, y0 / pixelsPerUnit, x1 / pixelsPerUnit, y1 / pixelsPerUnit);
        }

        /// <summary>
        /// Where a text's glyphs are actually drawn, in the local space of <paramref name="space"/> (reference pixels): the same layout
        /// the text renders with, overflow included, so a string wider than its rect shows as wider than its rect.
        /// </summary>
        public static UnityEngine.Rect Drawn(Text text, RectTransform space)
        {
            var gen = new TextGenerator();
            var rect = text.rectTransform.rect;
            gen.Populate(text.text, text.GetGenerationSettings(rect.size));
            var g = Glyphs(gen, text.pixelsPerUnit); if (g.width <= 0 && g.height <= 0) return UnityEngine.Rect.zero;
            // the generator lays out about the rect's pivot; the text draws it in the rect's own space
            Vector2 a = space.InverseTransformPoint(text.rectTransform.TransformPoint(new Vector3(g.xMin, g.yMin)));
            Vector2 b = space.InverseTransformPoint(text.rectTransform.TransformPoint(new Vector3(g.xMax, g.yMax)));
            return UnityEngine.Rect.MinMaxRect(Mathf.Min(a.x, b.x), Mathf.Min(a.y, b.y), Mathf.Max(a.x, b.x), Mathf.Max(a.y, b.y));
        }
    }

    /// <summary>
    /// A demo's story HUD: one canvas holding the shared pieces, in the order they are drawn (pins under everything, the end
    /// card over everything). A demo makes one, feeds each piece from its own model every frame, and disposes it with its scene.
    /// The HUD is drawn LAST: in play its canvas is a screen-space overlay, composited after the scene and all of its
    /// post-processing, so no lamp's bloom, glow or halo and nothing in the world is ever drawn over a panel. (In the Editor's
    /// edit-mode stills, where only a camera renders, it falls back to that camera's space.)
    /// </summary>
    public sealed class StoryHud : IDisposable
    {
        public GameObject Root { get; }
        public Canvas Canvas { get; }
        public HudSprites Sprites { get; } = new HudSprites();
        public Font Font { get; }
        public AlarmPinLayer Pins { get; }
        public TopStripView Strip { get; }
        public ChainCardView Card { get; }
        public LineChartView Chart { get; }
        public CaptionBoxView Caption { get; }
        public EndCardView End { get; }
        /// <summary>A layer of the demo's own (a banner, a problem line), drawn over the pins and under the story pieces.</summary>
        public RectTransform Extras { get; }

        /// <param name="inScene">A CONTROL: draw the HUD in the camera's own space, under the scene's post-processing, as a HUD must not be. A render's panel check then has something to fail on.</param>
        public StoryHud(Camera camera, string name = "Story HUD", int sortingOrder = 50, bool inScene = false)
        {
            Root = new GameObject(name, typeof(RectTransform));
            Font = Resources.GetBuiltinResource<Font>("LegacyRuntime.ttf");
            this.camera = camera;
            Canvas = Root.AddComponent<Canvas>(); Canvas.renderMode = Application.isPlaying && !inScene ? RenderMode.ScreenSpaceOverlay : RenderMode.ScreenSpaceCamera;
            Canvas.worldCamera = camera; Canvas.planeDistance = 1; Canvas.sortingOrder = sortingOrder;
            var scaler = Root.AddComponent<CanvasScaler>(); scaler.uiScaleMode = CanvasScaler.ScaleMode.ScaleWithScreenSize;
            scaler.referenceResolution = new Vector2(HudTheme.ReferenceWidth, HudTheme.ReferenceHeight); scaler.matchWidthOrHeight = 1;
            Pins = new AlarmPinLayer(this);
            Extras = HudUi.Rect("Extras", Root.transform); HudUi.Stretch(Extras);
            Strip = new TopStripView(this);
            Card = new ChainCardView(this);
            Chart = new LineChartView(this);
            Caption = new CaptionBoxView(this);
            End = new EndCardView(this);
        }

        readonly Camera camera;
        public bool Visible { get => Root.activeSelf; set => Root.SetActive(value); }

        /// <summary>A panel as it stands on screen: its name, its rectangle in screen pixels (origin bottom left) and how much of it is there.</summary>
        public struct Panel { public string Name; public Rect Pixels; public float Alpha; }

        static readonly Vector3[] corners = new Vector3[4];
        Rect Pixels(RectTransform rect)
        {
            rect.GetWorldCorners(corners); Vector2 a = corners[0], b = corners[2];
            if (Canvas.renderMode != RenderMode.ScreenSpaceOverlay && camera != null) { a = camera.WorldToScreenPoint(corners[0]); b = camera.WorldToScreenPoint(corners[2]); }
            return Rect.MinMaxRect(Mathf.Min(a.x, b.x), Mathf.Min(a.y, b.y), Mathf.Max(a.x, b.x), Mathf.Max(a.y, b.y));
        }

        /// <summary>The panels drawn now. A demo adds its own (<paramref name="extra"/>); a render samples their pixels, and the pin layer keeps markers off them.</summary>
        public List<Panel> Panels(IEnumerable<RectTransform> extra = null)
        {
            var list = new List<Panel>();
            void Add(string name, RectTransform rect, float alpha) { if (rect != null && rect.gameObject.activeInHierarchy && alpha > 0.001f) list.Add(new Panel { Name = name, Pixels = Pixels(rect), Alpha = alpha }); }
            Add("strip", Strip.Box, 1); Add("caption", Caption.Box, Caption.State.Alpha); Add("card", Card.Box, Card.State.CardAlpha(Card.LastS)); Add("chart", Chart.Box, Chart.State.Alpha(Chart.LastS)); Add("end card", End.Box, 1);
            if (extra != null) foreach (var rect in extra) Add(rect.name, rect, 1);
            return list;
        }

        /// <summary>A text drawn on a panel with a background, and whether it stays inside that panel with the panel's padding.</summary>
        public struct TextFit
        {
            public string Panel, Text; public Rect PanelRect, Glyphs; public float PadX;
            /// <summary>The glyphs lie inside the panel, at least <see cref="PadX"/> from each side (half a pixel of rounding allowed).</summary>
            public bool Inside => Glyphs.xMin >= PanelRect.xMin + PadX - 0.5f && Glyphs.xMax <= PanelRect.xMax - PadX + 0.5f
                && Glyphs.yMin >= PanelRect.yMin - 0.5f && Glyphs.yMax <= PanelRect.yMax + 0.5f;
        }

        /// <summary>
        /// Every text the HUD draws on a background now (the top strip, the caption box, the chain card, the line chart, the end card and the device
        /// tags under the pins), each with its panel, in that panel's local reference pixels. A render records these for every frame
        /// and a test checks them: no text may be wider than the box it sits in.
        /// </summary>
        public List<TextFit> TextFits()
        {
            var list = new List<TextFit>();
            void Add(string name, RectTransform box, float pad)
            {
                if (box == null || !box.gameObject.activeInHierarchy) return;
                foreach (var text in box.GetComponentsInChildren<Text>(false))
                {
                    if (string.IsNullOrEmpty(text.text) || !text.enabled) continue;
                    list.Add(new TextFit { Panel = name, Text = text.text, PanelRect = box.rect, Glyphs = HudUi.Drawn(text, box), PadX = pad });
                }
            }
            Add("strip", Strip.Box, TopStripView.PadX); Add("caption", Caption.Box, CaptionBoxView.PadX); Add("card", Card.Box, ChainCardView.PadX); Add("chart", Chart.Box, LineChartView.PadX);
            Add("end card", End.Box, EndCardView.PadX);
            foreach (var tag in Pins.Tags) Add("tag", tag, AlarmPinLayer.TagPadX);
            return list;
        }

        /// <summary>The frame's size in reference pixels: the height is always the reference height, the width follows the aspect.</summary>
        public Vector2 FrameSize
        {
            get { var rect = ((RectTransform)Root.transform).rect; return rect.height > 1 ? new Vector2(rect.width, rect.height) : new Vector2(HudTheme.ReferenceWidth, HudTheme.ReferenceHeight); }
        }

        /// <summary>Every string the HUD is drawing now: what a render's text audit lists.</summary>
        public IEnumerable<string> DrawnText()
        {
            foreach (var text in Root.GetComponentsInChildren<Text>(false))
            {
                if (string.IsNullOrEmpty(text.text) || !text.enabled || text.canvasRenderer.GetInheritedAlpha() <= 0.01f) continue;
                yield return text.text;
            }
        }

        public void Dispose()
        {
            Sprites.Dispose();
            if (Root == null) return;
            if (Application.isPlaying) UnityEngine.Object.Destroy(Root); else UnityEngine.Object.DestroyImmediate(Root);
        }
    }

    /// <summary>The small right-aligned strip at the top: RECORDED · place · clock · rate.</summary>
    public sealed class TopStripView
    {
        public const int FontPx = 18;
        /// <summary>Space between the strip's words and each side of its box, in reference pixels.</summary>
        public const float PadX = 14;
        readonly StoryHud hud; readonly Image scrim; readonly Text text; readonly RectTransform box;
        public RectTransform Box => box;
        public TopStripView(StoryHud hud)
        {
            this.hud = hud;
            box = HudUi.Rect("Top strip", hud.Root.transform);
            scrim = HudUi.Image("Scrim", box, hud.Sprites.Rounded(), HudSprites.C(HudTheme.Scrim), true); HudUi.Stretch(scrim.rectTransform);
            text = HudUi.Text("Text", box, hud.Font, FontPx, HudSprites.C(HudTheme.Ink), TextAnchor.MiddleCenter); HudUi.Stretch(text.rectTransform);
        }
        /// <summary>One line (see <see cref="TopStrip.Text(string, string, string, string, string)"/>); empty hides the strip.</summary>
        public void Set(string line)
        {
            box.gameObject.SetActive(!string.IsNullOrEmpty(line));
            if (string.IsNullOrEmpty(line)) return;
            var fit = HudUi.Fit(text, line, hud.FrameSize.x - 2 * HudTheme.SafeMarginPx - 2 * PadX);
            // the words are laid out in the box less its padding: the width they were measured and wrapped at
            text.rectTransform.offsetMin = new Vector2(PadX, 0); text.rectTransform.offsetMax = new Vector2(-PadX, 0);
            var height = fit.Lines > 1 ? fit.Height + 12 : 34;
            HudUi.Pin(box, Vector2.one, Vector2.one, new Vector2(-HudTheme.SafeMarginPx, -28), new Vector2(fit.Width + 2 * PadX, height));
        }
        /// <summary>The strip's lower edge, in reference pixels below the frame's top: the caption box stands under it.</summary>
        public const float BottomPx = 62;
    }

    /// <summary>
    /// The caption box: top centre, under the strip, as wide as its words and no wider, fading between lines. It is never at the
    /// bottom of the frame, where a video player writes its subtitles. Its width is the MEASURED width of the words in the HUD's own
    /// font and size, plus <see cref="PadX"/> each side, up to <see cref="MaxWidthShare"/> of the frame; words wider than that wrap
    /// onto another line at the same size, so no word is ever drawn past the box.
    /// </summary>
    public sealed class CaptionBoxView
    {
        public const float TopPx = TopStripView.BottomPx + 22, PadX = 30, PadTop = 13, PadBottom = 15;
        /// <summary>The widest the box may be, as a share of the frame's width.</summary>
        public const float MaxWidthShare = 0.72f;
        readonly StoryHud hud; readonly RectTransform box; readonly CanvasGroup group; readonly Image scrim, rule; readonly Text kicker, caption, note;
        public CaptionBoxState State { get; } = new CaptionBoxState();
        public RectTransform Box => box;
        /// <summary>Where the box's top edge stands, in reference pixels below the frame's top. A tall frame may move it.</summary>
        public float Top { get; set; } = TopPx;
        public CaptionBoxView(StoryHud hud)
        {
            this.hud = hud;
            box = HudUi.Rect("Caption box", hud.Root.transform); group = HudUi.Group(box);
            scrim = HudUi.Image("Scrim", box, hud.Sprites.Rounded(), HudSprites.C(HudTheme.Scrim), true); HudUi.Stretch(scrim.rectTransform);
            rule = HudUi.Image("Rule", box, null, HudSprites.C(HudTheme.Blue));
            kicker = HudUi.Text("Kicker", box, hud.Font, HudTheme.MarkPx, HudSprites.C(HudTheme.Dim), TextAnchor.UpperCenter);
            caption = HudUi.Text("Caption", box, hud.Font, HudTheme.CaptionPx, HudSprites.C(HudTheme.Ink), TextAnchor.UpperCenter);
            note = HudUi.Text("Note", box, hud.Font, HudTheme.MarkPx + 2, HudSprites.C(HudTheme.Dim), TextAnchor.UpperCenter);
        }
        /// <summary>Asks for a caption and draws the box as its fade stands at <paramref name="nowS"/>.</summary>
        public void Set(CaptionContent content, double nowS) { State.Set(content, nowS); Draw(); }
        public void Cut() => State.Cut();
        readonly (string From, float Width, string To)[] broken = new (string, float, string)[3];
        /// <summary>A text with the line breaks its box needs, worked out once for each text and width.</summary>
        string Broken(int i, Text text, string value, float width)
        {
            // Fit's own two pixels of slack are taken off here, so a line that fits here is on one line there
            if (broken[i].From != value || broken[i].Width != width) broken[i] = (value, width, CaptionBreaks.Fit(value, width - 4, line => HudUi.Width(text, line)));
            return broken[i].To;
        }
        void Draw()
        {
            var c = State.Shown; var visible = State.Alpha > 0.001f && !c.IsEmpty;
            box.gameObject.SetActive(visible);
            if (!visible) return;
            group.alpha = State.Alpha;
            var kick = c.Kicker.ToUpperInvariant();
            // a tall frame is narrow: there the box may use all of it between the safe margins
            var safe = hud.FrameSize.x - 2 * HudTheme.SafeMarginPx; var maxWidth = hud.FrameSize.x < hud.FrameSize.y ? safe : Mathf.Min(MaxWidthShare * hud.FrameSize.x, safe);
            var text = maxWidth - 2 * PadX;
            var k = HudUi.Fit(kicker, Broken(0, kicker, kick, text), text); var t = HudUi.Fit(caption, Broken(1, caption, c.Text, text), text); var n = HudUi.Fit(note, Broken(2, note, c.Note, text), text);
            var lines = t.Lines; var noteLines = n.Lines;
            var width = Mathf.Max(k.Width, Mathf.Max(t.Width, n.Width)) + 2 * PadX;
            float lineH = Mathf.Max(HudTheme.CaptionPx * 1.25f, lines > 0 ? t.Height / lines : 0), kickH = kick.Length > 0 ? Mathf.Max(HudTheme.MarkPx + 9, k.Height + 4) : 0;
            var noteH = noteLines * Mathf.Max(HudTheme.MarkPx + 7f, noteLines > 0 ? n.Height / noteLines : 0);
            var height = PadTop + kickH + lines * lineH + (noteLines > 0 ? noteH + (lines > 0 ? 6 : 0) : 0) + PadBottom;
            HudUi.Pin(box, new Vector2(0.5f, 1), new Vector2(0.5f, 1), new Vector2(0, -Top), new Vector2(width, height));
            HudUi.Pin(rule.rectTransform, new Vector2(0.5f, 1), new Vector2(0.5f, 1), Vector2.zero, new Vector2(width - 2 * HudTheme.CornerRadiusPx, 3));
            rule.color = HudSprites.C(c.Tone == CaptionTone.Platform ? HudTheme.Blue : HudTheme.Dim);
            kicker.gameObject.SetActive(kick.Length > 0); caption.gameObject.SetActive(lines > 0); note.gameObject.SetActive(noteLines > 0);
            // each text's rect is the box less its padding, so a wrapped line breaks inside the padding, never past it
            var inner = width - 2 * PadX;
            HudUi.Pin(kicker.rectTransform, new Vector2(0.5f, 1), new Vector2(0.5f, 1), new Vector2(0, -PadTop), new Vector2(inner, kickH));
            HudUi.Pin(caption.rectTransform, new Vector2(0.5f, 1), new Vector2(0.5f, 1), new Vector2(0, -PadTop - kickH), new Vector2(inner, lines * lineH));
            HudUi.Pin(note.rectTransform, new Vector2(0.5f, 1), new Vector2(0.5f, 1), new Vector2(0, -PadTop - kickH - lines * lineH - (lines > 0 ? 6 : 0)), new Vector2(inner, noteH));
        }
    }

    /// <summary>The end card: three levels on one scrim, in the middle of the frame.</summary>
    public sealed class EndCardView
    {
        public const int BridgePx = 44;
        /// <summary>Space between the card's words and each side of its box, in reference pixels.</summary>
        public const float PadX = 48;
        readonly StoryHud hud; readonly RectTransform box; readonly Image dim; readonly Text bridge, tagline, subline, small; readonly CanvasGroup[] levels = new CanvasGroup[3];
        public EndCardState State { get; } = new EndCardState();
        public RectTransform Box => box;
        public EndCardView(StoryHud hud)
        {
            this.hud = hud;
            // the card people read longest: the whole frame is darkened behind it, and its own backing is nearly solid
            dim = HudUi.Image("End card dim", hud.Root.transform, null, new Color(0, 0, 0, 0)); HudUi.Stretch(dim.rectTransform); dim.gameObject.SetActive(false);
            box = HudUi.Rect("End card", hud.Root.transform);
            var scrim = HudUi.Image("Scrim", box, hud.Sprites.Rounded(), HudSprites.C(HudTheme.Scrim.WithAlpha(HudTheme.SolidOpacity)), true); HudUi.Stretch(scrim.rectTransform);
            bridge = HudUi.Text("Bridge", box, hud.Font, BridgePx, HudSprites.C(HudTheme.Ink), TextAnchor.UpperCenter, true);
            tagline = HudUi.Text("Tagline", box, hud.Font, HudTheme.CaptionPx, HudSprites.C(HudTheme.Ink), TextAnchor.UpperCenter);
            subline = HudUi.Text("Subline", box, hud.Font, HudTheme.RowPx, HudSprites.C(HudTheme.BlueText), TextAnchor.UpperCenter);
            small = HudUi.Text("Small print", box, hud.Font, HudTheme.MarkPx + 2, HudSprites.C(HudTheme.Dim), TextAnchor.UpperCenter);
            levels[0] = HudUi.Group(bridge); levels[1] = HudUi.Group(tagline); levels[2] = HudUi.Group(small);
            box.gameObject.SetActive(false);
        }
        static int Lines(string s) => string.IsNullOrEmpty(s) ? 0 : s.Split('\n').Length;
        public void Set(EndCardContent content, double nowS)
        {
            State.Set(content, nowS); var c = State.Content;
            box.gameObject.SetActive(!c.IsEmpty); dim.gameObject.SetActive(!c.IsEmpty);
            if (c.IsEmpty) return;
            dim.color = new Color(0, 0, 0, HudTheme.FrameDim * State.Alpha[0]);
            var maxText = hud.FrameSize.x - 2 * HudTheme.SafeMarginPx - 2 * PadX;
            var fb = HudUi.Fit(bridge, c.Bridge, maxText); var ft = HudUi.Fit(tagline, c.Tagline, maxText); var fs = HudUi.Fit(subline, c.Subline, maxText); var fm = HudUi.Fit(small, c.SmallPrint, maxText);
            var textW = Mathf.Max(Mathf.Max(fb.Width, ft.Width), Mathf.Max(fs.Width, fm.Width)); var width = textW + 2 * PadX;
            float bridgeH = fb.Lines * Mathf.Max(BridgePx * 1.25f, fb.Lines > 0 ? fb.Height / fb.Lines : 0), tagH = ft.Lines * Mathf.Max(HudTheme.CaptionPx * 1.25f, ft.Lines > 0 ? ft.Height / ft.Lines : 0),
                subH = fs.Lines * Mathf.Max(HudTheme.RowPx * 1.3f, fs.Lines > 0 ? fs.Height / fs.Lines : 0), smallH = fm.Lines * Mathf.Max(HudTheme.MarkPx + 8f, fm.Lines > 0 ? fm.Height / fm.Lines : 0);
            const float pad = 36, gap = 26;
            var height = pad + bridgeH + gap + tagH + 8 + subH + gap + smallH + pad;
            HudUi.Pin(box, new Vector2(0.5f, 0.54f), new Vector2(0.5f, 0.5f), Vector2.zero, new Vector2(width, height)); width = textW;
            var y = -pad; var top = new Vector2(0.5f, 1);
            HudUi.Pin(bridge.rectTransform, top, top, new Vector2(0, y), new Vector2(width, bridgeH)); y -= bridgeH + gap;
            HudUi.Pin(tagline.rectTransform, top, top, new Vector2(0, y), new Vector2(width, tagH)); y -= tagH + 8;
            HudUi.Pin(subline.rectTransform, top, top, new Vector2(0, y), new Vector2(width, subH)); y -= subH + gap;
            HudUi.Pin(small.rectTransform, top, top, new Vector2(0, y), new Vector2(width, smallH));
            levels[0].alpha = State.Alpha[0]; levels[1].alpha = State.Alpha[1]; levels[2].alpha = State.Alpha[2];
            var sub = subline.color; sub.a = State.Alpha[1]; subline.color = sub;
        }
    }
}
