// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Collections.Generic;
using UnityEngine;

namespace DeviceChain.Sitepulse.Visuals
{
    /// <summary>
    /// The fuel attendant: a site worker built here from boxes and tubes (no imported rig), jointed at the hips, shoulders and elbows,
    /// so it can walk to a truck, reach out and couple the nozzle, hold it, and step back. Its materials are the site worker model's own
    /// (work clothes, high-visibility vest, reflective bands, skin, boots), so it reads as the same person the site has always had.
    ///
    /// <see cref="Pose"/> places it each frame: where its feet are, which way it faces, how far into a step it is, and where its right
    /// hand should be (a two-bone reach from the shoulder, elbow bent outward and down; null rests the arm at its side). Faces +Z.
    /// </summary>
    public sealed class FuelAttendant : MonoBehaviour
    {
        // the body, in metres, feet at the origin (the worker model's proportions, ArtSource/props/build_props.py worker())
        const float HipY = 0.92f, ShoulderY = 1.42f, ShoulderX = 0.25f, Upper = 0.31f, Fore = 0.29f;
        Transform hipL, hipR, shoulderL, shoulderR, elbowR, elbowL, body;
        readonly List<Mesh> meshes = new List<Mesh>();

        /// <summary>Where the right hand's grip is now, in world space.</summary>
        public Vector3 Hand { get; private set; }

        /// <summary>Builds the figure. <paramref name="source"/> lends its materials by name (workwear, hivis, reflect, skin, rubber).</summary>
        public static FuelAttendant Build(Transform parent, GameObject source)
        {
            var go = new GameObject("Fuel attendant") { hideFlags = HideFlags.DontSave };
            go.transform.SetParent(parent, false);
            var a = go.AddComponent<FuelAttendant>();
            a.Make(Materials(source));
            return a;
        }

        static Dictionary<string, Material> Materials(GameObject source)
        {
            var map = new Dictionary<string, Material>();
            if (source != null)
                foreach (var r in source.GetComponentsInChildren<Renderer>(true))
                    foreach (var m in r.sharedMaterials)
                        if (m != null)
                            foreach (var key in new[] { "workwear", "hivis", "reflect", "skin", "rubber" })
                                if (m.name.ToLowerInvariant().Contains(key) && !map.ContainsKey(key)) map[key] = m;
            return map;
        }

        void Make(Dictionary<string, Material> mats)
        {
            Material M(string k) => mats.TryGetValue(k, out var m) ? m : null;
            body = Node("Body", transform, Vector3.zero);
            // legs swing from the hips
            hipL = Node("Hip L", body, new Vector3(-0.12f, HipY, 0f));
            hipR = Node("Hip R", body, new Vector3(0.12f, HipY, 0f));
            foreach (var hip in new[] { hipL, hipR })
            {
                Part(hip, Box(new Vector3(-0.075f, -HipY + 0.1f, -0.07f), new Vector3(0.075f, -0.04f, 0.08f)), M("workwear"));
                Part(hip, Box(new Vector3(-0.07f, -HipY, -0.06f), new Vector3(0.07f, -HipY + 0.1f, 0.16f)), M("rubber"));
            }
            Part(body, Box(new Vector3(-0.2f, 0.84f, -0.1f), new Vector3(0.2f, 1.0f, 0.1f)), M("workwear"));             // hips
            Part(body, Box(new Vector3(-0.22f, 1.0f, -0.12f), new Vector3(0.22f, 1.48f, 0.12f)), M("hivis"));            // vest
            foreach (var y in new[] { 1.12f, 1.3f })
                Part(body, Box(new Vector3(-0.225f, y, -0.125f), new Vector3(0.225f, y + 0.05f, 0.125f)), M("reflect"));  // its bands
            Part(body, Tube(new Vector3(0, 1.48f, 0), new Vector3(0, 1.54f, 0), 0.06f, 0.06f, 8), M("skin"));            // neck
            Part(body, Tube(new Vector3(0, 1.54f, 0.01f), new Vector3(0, 1.70f, 0.01f), 0.1f, 0.09f, 10), M("skin"));    // head
            Part(body, Tube(new Vector3(0, 1.68f, 0.01f), new Vector3(0, 1.78f, 0.01f), 0.125f, 0.09f, 12), M("reflect")); // hard hat
            Part(body, Tube(new Vector3(0, 1.68f, 0.03f), new Vector3(0, 1.70f, 0.03f), 0.145f, 0.145f, 12), M("reflect"));
            // arms: shoulder and elbow joints, each segment along its joint's -Y
            shoulderL = Node("Shoulder L", body, new Vector3(-ShoulderX, ShoulderY, 0f));
            shoulderR = Node("Shoulder R", body, new Vector3(ShoulderX, ShoulderY, 0f));
            elbowL = Node("Elbow L", shoulderL, new Vector3(0, -Upper, 0));
            elbowR = Node("Elbow R", shoulderR, new Vector3(0, -Upper, 0));
            foreach (var (s, e) in new[] { (shoulderL, elbowL), (shoulderR, elbowR) })
            {
                Part(s, Tube(Vector3.zero, new Vector3(0, -Upper, 0), 0.058f, 0.05f, 7), M("hivis"));
                Part(e, Tube(Vector3.zero, new Vector3(0, -Fore, 0), 0.05f, 0.045f, 7), M("workwear"));
                Part(e, Box(new Vector3(-0.04f, -Fore - 0.09f, -0.045f), new Vector3(0.04f, -Fore, 0.045f)), M("skin")); // glove
            }
        }

        /// <summary>
        /// Places the figure: feet at <paramref name="feet"/>, facing <paramref name="facing"/>, <paramref name="stride"/> metres walked so
        /// far (it swings the legs and arms), and the right hand at <paramref name="handTarget"/> (null: at its side).
        /// </summary>
        public void Pose(Vector3 feet, Quaternion facing, float stride, bool walking, Vector3? handTarget)
        {
            transform.SetPositionAndRotation(feet, facing);
            var phase = stride / 0.7f * Mathf.PI;            // a step is 0.7 m
            var swing = walking ? Mathf.Sin(phase) * 24f : 0f;
            hipL.localRotation = Quaternion.Euler(swing, 0, 0);
            hipR.localRotation = Quaternion.Euler(-swing, 0, 0);
            body.localPosition = new Vector3(0, walking ? -0.02f * Mathf.Abs(Mathf.Cos(phase)) : 0f, 0);
            shoulderL.localRotation = Quaternion.Euler(-swing * 0.6f, 0, -6f);
            elbowL.localRotation = Quaternion.Euler(-12f, 0, 0);
            if (handTarget.HasValue) Reach(handTarget.Value);
            else
            {
                shoulderR.localRotation = Quaternion.Euler(swing * 0.6f - 8f, 0, 6f);
                elbowR.localRotation = Quaternion.Euler(-28f, 0, 0);
            }
            Hand = elbowR.TransformPoint(new Vector3(0, -Fore - 0.05f, 0));
        }

        /// <summary>Two-bone reach: the right arm's grip to <paramref name="target"/>, elbow out and down; a target out of reach is pointed at.</summary>
        void Reach(Vector3 target)
        {
            var s = shoulderR.position;
            var to = target - s;
            var d = Mathf.Clamp(to.magnitude, 0.05f, Upper + Fore + 0.05f - 0.001f);
            float a = Upper, b = Fore + 0.05f;
            // the elbow's angle from the law of cosines, and the shoulder's lift off the line to the target
            var elbowBend = Mathf.Acos(Mathf.Clamp((a * a + b * b - d * d) / (2 * a * b), -1f, 1f)) * Mathf.Rad2Deg;
            var lift = Mathf.Acos(Mathf.Clamp((a * a + d * d - b * b) / (2 * a * d), -1f, 1f)) * Mathf.Rad2Deg;
            var dir = to.normalized;
            var pole = (transform.right * 0.6f - transform.up).normalized;   // the elbow points out and down
            var bendAxis = Vector3.Cross(dir, pole).normalized;
            if (bendAxis.sqrMagnitude < 1e-6f) bendAxis = transform.right;
            // the upper arm: from straight at the target, rotated toward the pole by the shoulder's lift
            var upperDir = Quaternion.AngleAxis(lift, bendAxis) * dir;   // turning about Cross(dir, pole) by +angle turns dir toward the pole
            shoulderR.rotation = Quaternion.LookRotation(Vector3.Cross(upperDir, bendAxis), -upperDir);
            // the forearm bends back toward the target
            var foreDir = Quaternion.AngleAxis(-(180f - elbowBend), bendAxis) * upperDir;
            elbowR.rotation = Quaternion.LookRotation(Vector3.Cross(foreDir, bendAxis), -foreDir);
        }

        static Transform Node(string name, Transform parent, Vector3 at)
        {
            var t = new GameObject(name) { hideFlags = HideFlags.DontSave }.transform;
            t.SetParent(parent, false);
            t.localPosition = at;
            return t;
        }

        void Part(Transform parent, Mesh mesh, Material mat)
        {
            meshes.Add(mesh);
            var go = new GameObject(mesh.name) { hideFlags = HideFlags.DontSave };
            go.transform.SetParent(parent, false);
            go.AddComponent<MeshFilter>().sharedMesh = mesh;
            var r = go.AddComponent<MeshRenderer>();
            r.sharedMaterial = mat;
            r.shadowCastingMode = UnityEngine.Rendering.ShadowCastingMode.On;
        }

        void OnDestroy()
        {
            foreach (var m in meshes) if (m != null) DestroyImmediate(m);
        }

        static Mesh Box(Vector3 lo, Vector3 hi)
        {
            var v = new List<Vector3>(); var n = new List<Vector3>(); var t = new List<int>();
            void Face(Vector3 c, Vector3 u, Vector3 w, Vector3 normal)
            {
                int i = v.Count;
                v.Add(c - u - w); v.Add(c - u + w); v.Add(c + u + w); v.Add(c + u - w);
                for (var k = 0; k < 4; k++) n.Add(normal);
                // wound so the face looks along its normal
                if (Vector3.Dot(Vector3.Cross(w, u), normal) > 0) t.AddRange(new[] { i, i + 1, i + 2, i, i + 2, i + 3 });
                else t.AddRange(new[] { i, i + 2, i + 1, i, i + 3, i + 2 });
            }
            var c0 = (lo + hi) / 2; var h = (hi - lo) / 2;
            Face(c0 + Vector3.right * h.x, Vector3.up * h.y, Vector3.forward * h.z, Vector3.right);
            Face(c0 - Vector3.right * h.x, Vector3.up * h.y, Vector3.forward * h.z, Vector3.left);
            Face(c0 + Vector3.up * h.y, Vector3.right * h.x, Vector3.forward * h.z, Vector3.up);
            Face(c0 - Vector3.up * h.y, Vector3.right * h.x, Vector3.forward * h.z, Vector3.down);
            Face(c0 + Vector3.forward * h.z, Vector3.right * h.x, Vector3.up * h.y, Vector3.forward);
            Face(c0 - Vector3.forward * h.z, Vector3.right * h.x, Vector3.up * h.y, Vector3.back);
            var m = new Mesh { name = "Box", hideFlags = HideFlags.DontSave };
            m.SetVertices(v); m.SetNormals(n); m.SetTriangles(t, 0); m.RecalculateBounds();
            return m;
        }

        static Mesh Tube(Vector3 a, Vector3 b, float ra, float rb, int sides)
        {
            var v = new List<Vector3>(); var n = new List<Vector3>(); var t = new List<int>();
            var axis = (b - a).normalized;
            var side = Vector3.Cross(axis, Mathf.Abs(axis.y) > 0.9f ? Vector3.forward : Vector3.up).normalized;
            var up = Vector3.Cross(side, axis);
            for (var k = 0; k <= sides; k++)
            {
                var ang = k * Mathf.PI * 2f / sides;
                var o = side * Mathf.Cos(ang) + up * Mathf.Sin(ang);
                v.Add(a + o * ra); n.Add(o); v.Add(b + o * rb); n.Add(o);
            }
            for (var k = 0; k < sides; k++)
            {
                int i = k * 2;
                // wound so the face looks outward (a front face is the cross of its first two edges, Unity being left-handed)
                t.AddRange(new[] { i, i + 1, i + 2, i + 1, i + 3, i + 2 });
            }
            // caps
            foreach (var (c, r, dir) in new[] { (a, ra, -axis), (b, rb, axis) })
            {
                int centre = v.Count; v.Add(c); n.Add(dir);
                for (var k = 0; k <= sides; k++)
                {
                    var ang = k * Mathf.PI * 2f / sides;
                    v.Add(c + (side * Mathf.Cos(ang) + up * Mathf.Sin(ang)) * r); n.Add(dir);
                }
                for (var k = 0; k < sides; k++)
                {
                    if (dir != axis) t.AddRange(new[] { centre, centre + 1 + k, centre + 2 + k });
                    else t.AddRange(new[] { centre, centre + 2 + k, centre + 1 + k });
                }
            }
            var m = new Mesh { name = "Tube", hideFlags = HideFlags.DontSave };
            m.SetVertices(v); m.SetNormals(n); m.SetTriangles(t, 0); m.RecalculateBounds();
            return m;
        }
    }
}
