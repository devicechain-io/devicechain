// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using UnityEngine;
using UnityEngine.Rendering;

namespace DeviceChain.Sitepulse.Visuals
{
    /// <summary>
    /// The pit geofence as a thing on the site, for the story look: a dashed band of boundary paint draped on the ground along the
    /// fence ring of the feature file (the same ring the platform holds as the pit geofence), with a marker post at every
    /// <see cref="postSpacing"/> metres. The data layer draws the same ring as a dashed line over the scene; this one is lit and sits
    /// on the dirt, so it reads from a wide aerial and from machine height alike. Built once the terrain is, off until a caller sets
    /// <see cref="show"/>. Local presentation only.
    /// </summary>
    [ExecuteAlways]
    public sealed class GroundFence : MonoBehaviour
    {
        public QuarryTerrain terrain;
        [Tooltip("The generated feature file (its geofence.points).")]
        public TextAsset features;
        [Tooltip("The boundary paint (a lit, opaque material).")]
        public Material paint;
        [Tooltip("The marker posts (a lit, opaque material; the band near the top takes the paint).")]
        public Material post;
        [Tooltip("Drawn only while this is on: the story look turns it on, the data layer draws its own line.")]
        public bool show;
        [Tooltip("Band width (m).")]
        public float width = 1.1f;
        [Tooltip("Dash and gap along the ring (m).")]
        public Vector2 dash = new Vector2(6f, 3f);
        [Tooltip("Metres between marker posts.")]
        public float postSpacing = 24f;
        [Tooltip("Height the band sits above the sampled ground (m), against z-fighting with the terrain.")]
        public float lift = 0.07f;

        [Serializable] sealed class Spot { public float x, y, z; }
        [Serializable] sealed class Geofence { public Spot[] points; }
        [Serializable] sealed class FeatureFile { public Geofence geofence; }

        GameObject holder;
        MeshRenderer view;

        /// <summary>The ring's points (x, z in Unity metres) from a feature file's JSON, in file order.</summary>
        public static List<Vector2> Ring(string json)
        {
            var ring = new List<Vector2>();
            var f = JsonUtility.FromJson<FeatureFile>(json);
            if (f?.geofence?.points == null) return ring;
            foreach (var p in f.geofence.points) ring.Add(new Vector2(p.x, p.z));
            return ring;
        }

        /// <summary>The ring resampled every <paramref name="step"/> metres along its length, closed (the first point is not repeated).</summary>
        public static List<Vector2> Densify(IReadOnlyList<Vector2> ring, float step)
        {
            var o = new List<Vector2>();
            for (int i = 0; i < ring.Count; i++)
            {
                Vector2 a = ring[i], b = ring[(i + 1) % ring.Count];
                int n = Mathf.Max(1, Mathf.CeilToInt(Vector2.Distance(a, b) / step));
                for (int k = 0; k < n; k++) o.Add(Vector2.Lerp(a, b, k / (float)n));
            }
            return o;
        }

        void OnDisable() => Clear();

        void Clear()
        {
            if (holder != null) DestroyImmediate(holder);
            holder = null;
            view = null;
        }

        void LateUpdate()
        {
            if (holder == null && terrain != null && terrain.Built && features != null && paint != null) Build();
            if (view != null) view.enabled = show;
        }

        void Build()
        {
            Clear();
            var ring = Ring(features.text);
            if (ring.Count < 3)
            {
                Debug.LogWarning("[sitepulse] ground fence: the feature file holds no geofence ring; nothing is drawn");
                return;
            }

            var pts = Densify(ring, 1f);
            var n = pts.Count;
            var v = new List<Vector3>();
            var nrm = new List<Vector3>();
            var band = new List<int>();
            var posts = new List<int>();
            float H(Vector2 p) => terrain.HeightAt(p.x, p.y);
            Vector2 Side(int i)
            {
                var d = pts[(i + 1) % n] - pts[(i - 1 + n) % n];
                return new Vector2(d.y, -d.x).normalized;
            }

            // the band: quads between consecutive samples whose midpoint falls in a dash, each edge on the ground under it
            float along = 0f, period = dash.x + dash.y, nextPost = 0f;
            for (int i = 0; i < n; i++)
            {
                Vector2 a = pts[i], b = pts[(i + 1) % n];
                var seg = Vector2.Distance(a, b);
                if (Mathf.Repeat(along + seg * 0.5f, period) < dash.x)
                {
                    Vector2 sa = Side(i) * (width * 0.5f), sb = Side((i + 1) % n) * (width * 0.5f);
                    var q = v.Count;
                    foreach (var p in new[] { a - sa, a + sa, b - sb, b + sb })
                    {
                        v.Add(new Vector3(p.x, H(p) + lift, p.y));
                        nrm.Add(Vector3.up);
                    }
                    band.AddRange(new[] { q, q + 2, q + 1, q + 1, q + 2, q + 3 });
                }

                if (along >= nextPost)
                {
                    // a marker post just outside the band: dark square stake, a paint band near the top
                    var side = Side(i) * (width * 0.5f + 0.35f);
                    var c = a + side;
                    var y = H(c);
                    AddBox(v, nrm, posts, new Vector3(c.x, y - 0.3f, c.y), new Vector3(c.x, y + 1.15f, c.y), 0.09f);
                    AddBox(v, nrm, band, new Vector3(c.x, y + 1.15f, c.y), new Vector3(c.x, y + 1.45f, c.y), 0.095f);
                    nextPost += postSpacing;
                }

                along += seg;
            }

            var mesh = new Mesh { name = "Ground fence (generated)", indexFormat = IndexFormat.UInt32, subMeshCount = 2 };
            mesh.SetVertices(v);
            mesh.SetNormals(nrm);
            mesh.SetTriangles(band, 0);
            mesh.SetTriangles(posts, 1);
            mesh.RecalculateBounds();
            holder = new GameObject("Ground Fence (generated)") { hideFlags = HideFlags.DontSave };
            holder.transform.SetParent(transform, false);
            holder.AddComponent<MeshFilter>().sharedMesh = mesh;
            view = holder.AddComponent<MeshRenderer>();
            view.sharedMaterials = new[] { paint, post != null ? post : paint };
            view.shadowCastingMode = ShadowCastingMode.On;
            view.receiveShadows = true;
            view.enabled = show;
        }

        /// <summary>An upright square box from <paramref name="bottom"/> to <paramref name="top"/>, <paramref name="half"/> metres either side; faces flat-shaded.</summary>
        static void AddBox(List<Vector3> v, List<Vector3> nrm, List<int> tri, Vector3 bottom, Vector3 top, float half)
        {
            var faces = new[] { Vector3.forward, Vector3.back, Vector3.left, Vector3.right, Vector3.up };
            foreach (var f in faces)
            {
                Vector3 u = f == Vector3.up ? Vector3.right : Vector3.Cross(f, Vector3.up), w = f == Vector3.up ? Vector3.forward : Vector3.up;
                Vector3 c, du, dw;
                if (f == Vector3.up)
                {
                    c = top;
                    du = u * half;
                    dw = w * half;
                }
                else
                {
                    c = (bottom + top) * 0.5f + f * half;
                    du = u * half;
                    dw = w * ((top.y - bottom.y) * 0.5f);
                }

                var q = v.Count;
                v.Add(c - du - dw);
                v.Add(c + du - dw);
                v.Add(c - du + dw);
                v.Add(c + du + dw);
                for (int k = 0; k < 4; k++) nrm.Add(f);
                // wound clockwise seen from outside (Unity's front face)
                tri.AddRange(new[] { q, q + 2, q + 1, q + 1, q + 2, q + 3 });
            }
        }
    }
}
