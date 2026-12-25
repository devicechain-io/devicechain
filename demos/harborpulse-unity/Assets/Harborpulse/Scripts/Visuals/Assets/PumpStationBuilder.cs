// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using DeviceChain.Harborpulse.Model;
using UnityEngine;

namespace DeviceChain.Harborpulse.Visuals
{
    public static class PumpStationBuilder
    {
        // wet_well_m is measured from the well FLOOR, independently of harbour datum.
        public const float WellFloor = -4.4f;
        public static AssetRig Build(Placement p, Transform parent, HarborMaterials m, float wallZ)
        {
            var r = new AssetRig(p, parent);
            r.Box("Kiosk", new Vector3(-2, 2.2f, -1), new Vector3(8, 4.4f, 7), m.Brick);
            r.Part("Roof", new MeshKit().Gable(Vector3.zero, 9, 8, 1.5f), m.Slate, new Vector3(-2, 4.4f, -1));
            House(r, m, p.Device.Quay.IndexOf("east", System.StringComparison.OrdinalIgnoreCase) >= 0);
            r.Part("ControlCabinet", new MeshKit().Box(new Vector3(3.1f, 1.1f, 2), new Vector3(1.4f, 2.2f, .6f))
                .Box(new Vector3(3.1f,2.25f,2),new Vector3(1.55f,.12f,.75f)), m.Steel, Vector3.zero);
            r.Part("Ammeter", new MeshKit().Pipe(Vector3.zero, Vector3.forward, 0.38f, 0.04f, 16), m.GaugeBoard, new Vector3(3.1f, 1.55f, 2.33f));
            var needle = r.Add("CurrentNeedle", new Vector3(3.1f, 1.55f, 2.40f));
            new MeshKit().Box(new Vector3(0, 0.14f, 0), new Vector3(0.025f, 0.3f, 0.025f)).Spawn("Needle", needle, m.DarkSteel);
            var c = new Vector3((float)WellFootprint.LocalX, WellFloor, (float)WellFootprint.LocalZ);
            r.Part("ConcreteWell", new MeshKit().Shell(Vector3.zero, (float)WellFootprint.RadiusM, 4.5f, 0.22f, 180, 360), m.Coping, c);
            r.Part("GlassSection", new MeshKit().Shell(Vector3.zero, 2.43f, 4.5f, 0.025f, 0, 180), m.WellGlass, c, false);
            r.Part("WellFloor", new MeshKit().Cylinder(Vector3.zero, 2.4f, 0.12f, 24), m.Coping, c - Vector3.up * 0.12f);
            r.Part("WellSurface", new MeshKit().Cylinder(Vector3.zero, 2.19f, 0.025f, 48), m.WetWell, c, false);
            // the cut-away is the scene's one deliberate x-ray, so it carries its own cool work light: without it the well is unreadable at night
            var wellLight = r.Add("WellLight", c + new Vector3(0, 4.3f, 0.6f)).gameObject.AddComponent<Light>();
            wellLight.type = LightType.Point; wellLight.range = 7.5f; wellLight.intensity = 5f; wellLight.color = new Color(0.82f, 0.9f, 1f); wellLight.shadows = LightShadows.None;
            r.Part("Motor", new MeshKit().Cylinder(Vector3.zero, 0.55f, 0.9f, 16), m.Steel, c + new Vector3(0, 0.2f, -0.4f));
            var impeller = r.Add("Impeller", c + new Vector3(0, 0.35f, 0.85f));
            var blades = new MeshKit();
            for (var i = 0; i < 4; i++) blades.Box(Vector3.zero, new Vector3(1.55f, 0.10f, 0.25f), i * 45);
            blades.Spawn("Blades", impeller, m.Flow);
            // the three fixed levels are named for a viewer; the tenant's own rule level names its source and is an engineer's tag
            Marker(r, m, "LowCutoff", (float)PumpPresentation.LowCutoffM, m.Steel, WorldText.PumpStops, 0, new Color(0.62f, 0.68f, 0.74f));
            Marker(r, m, "HighMarker", (float)PumpPresentation.HighMarkerM, m.Major, WorldText.AlarmLevel, 0, new Color(1f, 0.62f, 0.2f));
            Marker(r, m, "FloatMarker", (float)PumpPresentation.FloatMarkerM, m.GaugeBoard, WorldText.FloatSwitch, 0, new Color(0.92f, 0.92f, 0.88f));
            Marker(r, m, "AttributeMarker", 0, m.Minor, WorldText.AttributeRule, -1.9f, new Color(1f, 0.85f, 0.35f), -AttributeTagDropM, true);
            r["AttributeMarker"].gameObject.SetActive(false);
            r.Part("Float", new MeshKit().Ball(Vector3.zero, 0.18f), m.WorldCue, c + new Vector3(1.3f, 3.2f, 0));
            r.Part("FloatChain", new MeshKit().Cylinder(Vector3.zero, 0.025f, 1.2f, 6), m.Steel, c + new Vector3(1.3f, 3.2f, 0));
            var fittings = new MeshKit(); var plumbing = new MeshKit();
            for (var i = 0; i < 5; i++)
                fittings.Box(new Vector3(3.1f,.4f+i*.13f,2.315f),new Vector3(.95f,.045f,.045f));
            fittings.Box(new Vector3(3.63f,1.25f,2.34f),new Vector3(.08f,.3f,.06f))
                .Box(new Vector3(-2.85f,1.3f,2.7f),new Vector3(.05f,.4f,.07f)).Box(new Vector3(-3.15f,1.3f,2.7f),new Vector3(.05f,.4f,.07f));
            // The open front and the level markers remain unobstructed. Rails and guide pipes occupy the rear half only.
            for (var s = -1; s <= 1; s += 2)
            {
                plumbing.Pipe(c+new Vector3(s*.8f,.45f,-.9f),Vector3.up,.16f,4.3f,8);
                for (var y = 1f; y <= 4; y += 1.5f)
                    plumbing.Pipe(c+new Vector3(s*.8f,y,-.9f),Vector3.up,.25f,.1f,8);
                fittings.Beam(c+new Vector3(s*1.1f,.2f,-1.25f),c+new Vector3(s*1.1f,4.5f,-1.25f),.07f);
                plumbing.Beam(c+new Vector3(s*1.9f,4.5f,-.6f),c+new Vector3(s*1.9f,5.4f,-.6f),.06f);
            }
            for (var y = .4f; y < 4.4f; y += .4f)
                fittings.Beam(c+new Vector3(-1.1f,y,-1.25f),c+new Vector3(1.1f,y,-1.25f),.045f);
            plumbing.Beam(c+new Vector3(-1.9f,5.4f,-.6f),c+new Vector3(1.9f,5.4f,-.6f),.065f)
                .Box(c+new Vector3(0,4.58f,-1.65f),new Vector3(2.4f,.13f,.8f));
            // (a spoked valve handwheel stood here: a ring with a cross in it, which at any distance read as a crosshair glyph drawn on the
            // picture. The valve keeps its stub and a plain cap.)
            plumbing.Pipe(new Vector3(4.35f,.9f,1.5f),Vector3.forward,.12f,.5f,8);
            fittings.Box(new Vector3(4.35f,.9f,2.02f),new Vector3(.3f,.3f,.06f));
            r.Part("WellPipework",plumbing,m.Steel,Vector3.zero);
            r.Part("CabinetLouvresAndValve",fittings,m.DarkSteel,Vector3.zero);
            var outZ = wallZ - r.Root.localPosition.z;
            r.Part("DischargePipe", new MeshKit().Rod(new Vector3(0, -0.6f, -0.4f), new Vector3(0, -0.6f, outZ), 0.4f), m.DarkSteel, Vector3.zero);
            r.Part("Outfall", new MeshKit().Pipe(Vector3.zero, Vector3.forward, 0.55f, 1.3f, 20), m.Steel, new Vector3(0, -1.0f, outZ));
            var flap = r.Add("OutfallFlap", new Vector3(0, -0.43f, outZ + 1.31f));
            new MeshKit().Pipe(new Vector3(0, -0.55f, 0), Vector3.forward, 0.52f, 0.06f, 20).Spawn("HingedFlap", flap, m.DarkSteel);
            r.Part("OutfallJet", new MeshKit().Pipe(Vector3.zero, new Vector3(0, -0.18f, 1), 0.28f, 1, 10), m.Jet, new Vector3(0, -1, outZ + 1.4f), false);
            // the alarm pin stands over the pump house's ridge
            r["Beacon"].localPosition = new Vector3(-2, 7.0f, -1);
            r["CardAnchor"].localPosition = new Vector3(8, 2.2f, 6);
            r.MergeFixed("ConcreteWell", "WellFloor");
            r.MergeFixed("ControlCabinet", "Motor", "WellPipework", "Outfall");
            r.MergeFixed("HouseIronwork", "DischargePipe", "CabinetLouvresAndValve");
            return r;
        }
        /// <summary>
        /// What makes the brick box a pump house: a stone plinth, quoins, sills and heads, a pair of panelled doors under a lit lamp, tall
        /// windows, louvres at the back, gutters, and a vented ridge. The box's own frame: x -6..2, z -4.5..2.5, eaves at 4.4.
        /// </summary>
        static void House(AssetRig r, HarborMaterials m, bool east)
        {
            const float x0 = -6, x1 = 2, z0 = -4.5f, z1 = 2.5f, door = -3;
            var stone = new MeshKit().Box(new Vector3(-2, .2f, -1), new Vector3(8.2f, .4f, 7.2f)).Box(new Vector3(-2, 4.22f, -1), new Vector3(8.16f, .2f, 7.16f));
            for (var i = 0; i < 9; i++)
                foreach (var x in new[] { x0, x1 }) foreach (var z in new[] { z0, z1 })
                {
                    float w = i % 2 == 0 ? .62f : .36f, d = i % 2 == 0 ? .36f : .62f; float sx = x < 0 ? -1 : 1, sz = z < 0 ? -1 : 1;
                    stone.Box(new Vector3(x + sx * .04f - sx * w / 2, .6f + i * .41f, z + sz * .04f - sz * d / 2), new Vector3(w, .37f, d));
                }
            stone.Box(new Vector3(door, 2.86f, z1 + .05f), new Vector3(2.5f, .32f, .18f)).Box(new Vector3(door, .06f, z1 + .4f), new Vector3(2.3f, .12f, .7f));
            var trim = new MeshKit(); var leaf = new MeshKit(); var glass = new MeshKit(); var iron = new MeshKit();
            for (var s = -1; s <= 1; s += 2)
            {
                trim.Box(new Vector3(door + s * 1.06f, 1.4f, z1 + .05f), new Vector3(.14f, 2.6f, .16f));
                var cx = door + s * .5f;
                leaf.Box(new Vector3(cx, 1.4f, z1 + .06f), new Vector3(.96f, 2.56f, .08f));
                foreach (var pane in new[] { new Vector2(.72f, .85f), new Vector2(1.95f, 1.2f) })
                {
                    // each panel's raised frame, and planks inside it
                    leaf.Box(new Vector3(cx, pane.x + pane.y / 2, z1 + .115f), new Vector3(.9f, .09f, .05f)).Box(new Vector3(cx, pane.x - pane.y / 2, z1 + .115f), new Vector3(.9f, .09f, .05f));
                    for (var k = -1; k <= 1; k += 2) leaf.Box(new Vector3(cx + k * .4f, pane.x, z1 + .115f), new Vector3(.09f, pane.y, .05f));
                }
                for (var k = 0; k < 3; k++) iron.Box(new Vector3(door + s * .78f, .5f + k * .95f, z1 + .15f), new Vector3(.42f, .06f, .03f));
            }
            // a window: head and sill in stone, a painted frame, two mullions and a transom over dark glass
            void Window(Vector3 at, Vector3 along, Vector3 face)
            {
                Vector3 S(float w, float h, float d) => new Vector3(Mathf.Abs(along.x) * w + Mathf.Abs(face.x) * d, h, Mathf.Abs(along.z) * w + Mathf.Abs(face.z) * d);
                stone.Box(at + Vector3.up * 1.0f + face * .04f, S(1.5f, .26f, .14f)).Box(at - Vector3.up * .95f + face * .08f, S(1.5f, .14f, .24f));
                glass.Box(at + face * .015f, S(1.16f, 1.72f, .05f));
                for (var s = -1; s <= 1; s += 2) trim.Box(at + along * (s * .56f) + face * .04f, S(.09f, 1.74f, .09f)).Box(at + along * (s * .19f) + face * .04f, S(.045f, 1.7f, .06f)).Box(at + Vector3.up * (s * .83f) + face * .04f, S(1.2f, .08f, .09f));
                trim.Box(at + Vector3.up * .3f + face * .04f, S(1.1f, .06f, .07f));
            }
            Window(new Vector3(-.2f, 2.05f, z1), Vector3.right, Vector3.forward);
            foreach (var z in new[] { -2.6f, .6f }) { Window(new Vector3(x0, 2.05f, z), Vector3.forward, Vector3.left); Window(new Vector3(x1, 2.05f, z), Vector3.forward, Vector3.right); }
            // two louvred vents at the back
            foreach (var x in new[] { -4f, 0f })
            {
                iron.Box(new Vector3(x, 2.3f, z0 - .02f), new Vector3(1.5f, 1.5f, .06f));
                for (var k = 0; k < 9; k++) trim.Beam(new Vector3(x - .7f, 1.68f + k * .155f, z0 - .08f), new Vector3(x + .7f, 1.68f + k * .155f, z0 - .08f), .02f, .11f);
            }
            // gutters and downpipes, barge boards, and a vented ridge
            foreach (var z in new[] { -5.03f, 3.03f })
            {
                iron.Beam(new Vector3(-6.5f, 4.36f, z), new Vector3(2.5f, 4.36f, z), .13f);
                var wall = z < 0 ? z0 - .1f : z1 + .1f;
                foreach (var x in new[] { -5.75f, 1.75f }) iron.Beam(new Vector3(x, 4.36f, z), new Vector3(x, 4.02f, wall), .09f).Beam(new Vector3(x, 4.02f, wall), new Vector3(x, .1f, wall), .09f);
            }
            foreach (var x in new[] { -6.52f, 2.52f }) for (var s = -1; s <= 1; s += 2) trim.Beam(new Vector3(x, 4.36f, -1 + s * 4.02f), new Vector3(x, 5.9f, -1), .07f, .2f);
            trim.Box(new Vector3(-2, 6.02f, -1), new Vector3(1.5f, .5f, .9f));
            for (var k = 0; k < 3; k++) iron.Box(new Vector3(-2, 5.92f + k * .12f, -1), new Vector3(1.3f, .05f, .96f));
            r.Part("VentRoof", new MeshKit().Gable(new Vector3(-2, 6.27f, -1), 1.8f, 1.2f, .35f).Beam(new Vector3(-6.5f, 5.93f, -1), new Vector3(2.5f, 5.93f, -1), .16f), m.RoofBrown, Vector3.zero);
            // the lamp over the door: a hooded lantern on a bracket
            iron.Beam(new Vector3(door, 3.55f, z1), new Vector3(door, 3.55f, z1 + .5f), .05f).Cylinder(new Vector3(door, 3.42f, z1 + .5f), .24f, .16f, 10, .06f);
            r.Part("DoorLamp", new MeshKit().Ball(new Vector3(door, 3.38f, z1 + .5f), .1f), east ? m.EastTownLamp : m.TownLamp, Vector3.zero, false);
            r.Part("HouseStone", stone, m.Coping, Vector3.zero);
            r.Part("HouseTrim", trim, m.Trim, Vector3.zero);
            r.Part("Door", leaf, m.AwningGreen, Vector3.zero);
            r.Part("HouseGlass", glass, m.WindowsDark, Vector3.zero, false);
            r.Part("HouseIronwork", iron, m.DarkSteel, Vector3.zero);
        }
        /// <summary>
        /// The attribute rule's tag hangs this far under its own ring. The rule's level is the tenant's (it moves in the day) and stands at
        /// or near one of the three fixed levels, whose tags are written at their rings: at the same height the two tags were one smear.
        /// </summary>
        public const float AttributeTagDropM = .8f;
        static void Marker(AssetRig r, HarborMaterials m, string name, float level, Material material, string text, float tagX, Color tagColour, float tagY = 0, bool engineer = false)
        {
            var t = r.Part(name, new MeshKit().Ring(Vector3.zero, 2.24f, 0.06f), material, new Vector3((float)WellFootprint.LocalX, WellFloor + level, (float)WellFootprint.LocalZ));
            AssetRig.Tag(text, t, new Vector3(tagX, 0.08f + tagY, 2.5f), 0.10f, tagColour, engineer);
        }
    }
}
