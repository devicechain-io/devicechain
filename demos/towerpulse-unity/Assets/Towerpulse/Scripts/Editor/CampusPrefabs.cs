// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Collections.Generic;
using System.IO;
using UnityEditor;
using UnityEngine;
using UnityEngine.Rendering;

namespace DeviceChain.Towerpulse.EditorTools
{
    /// <summary>
    /// A prefab per model: the project's materials on it, and, for everything that appears many times, a LOD group that swaps in the lighter model with
    /// distance and drops the object when it is a few pixels. The buildings and the plant are placed once or twice and have parts that move, so they keep one
    /// level and their own node names.
    /// </summary>
    public static class CampusPrefabs
    {
        public const string Dir = "Assets/Towerpulse/Art/Prefabs/";
        static readonly HashSet<string> Whole = new HashSet<string> { "tower", "annex", "ahu", "chiller", "campus_ground" };
        static readonly HashSet<string> NoShadow = new HashSet<string> { "Lawn", "Plaza", "Paths", "Road", "RoadMarkings" };

        static GameObject Load(string file)
        {
            var go = AssetDatabase.LoadAssetAtPath<GameObject>(CampusScene.ModelDir + file + ".glb");
            if (go == null) throw new FileNotFoundException("the model " + file + ".glb is not imported under " + CampusScene.ModelDir);
            return go;
        }

        static Renderer[] Add(GameObject host, string file, string name)
        {
            var part = (GameObject)PrefabUtility.InstantiatePrefab(Load(file), host.transform);
            part.name = name;
            var rends = part.GetComponentsInChildren<Renderer>(true);
            foreach (var r in rends)
            {
                var ms = r.sharedMaterials;
                for (int i = 0; i < ms.Length; i++) ms[i] = CampusMaterials.For(ms[i]);
                r.sharedMaterials = ms;
                r.lightProbeUsage = LightProbeUsage.Off;
                if (r.transform.parent != null && (NoShadow.Contains(r.transform.parent.name) || r.transform.parent.name.StartsWith("Zone_") || r.transform.parent.name.StartsWith("Ceiling_")))
                    r.shadowCastingMode = ShadowCastingMode.Off;
            }
            return rends;
        }

        /// <summary>How much of the frame's height an object fills when each level takes over (before the quality level's LOD bias).</summary>
        static void Heights(string name, out float near, out float cull)
        {
            if (name.StartsWith("tree_") || name.StartsWith("block_")) { near = 0.8f; cull = 0.012f; }
            else if (name.StartsWith("person_")) { near = 0.25f; cull = 0.014f; }
            else if (name == "car") { near = 0.36f; cull = 0.008f; }
            else if (name == "shelf" || name == "wall_screen") { near = 0.08f; cull = 0.012f; }     // the books and the chart are only on the full model
            else { near = 0.2f; cull = 0.012f; }
        }

        public static GameObject Build(string name)
        {
            Directory.CreateDirectory(Dir);
            var host = new GameObject(name);
            try
            {
                var full = Add(host, name, "LOD0");
                if (!Whole.Contains(name))
                {
                    var light = Add(host, name + "_LOD1", "LOD1");
                    Heights(name, out var near, out var cull);
                    var group = host.AddComponent<LODGroup>();
                    group.SetLODs(new[] { new LOD(near, full), new LOD(cull, light) });
                    group.RecalculateBounds();
                }
                return PrefabUtility.SaveAsPrefabAsset(host, Dir + name + ".prefab");
            }
            finally { Object.DestroyImmediate(host); }
        }

        /// <summary>The <c>-executeMethod</c> entry point: the scene from the models, then the live scene's file is left as it is.</summary>
        public static void RebuildScene()
        {
            AssetDatabase.Refresh();
            Debug.Log("[towerpulse] scene: " + CampusScene.Build());
            AssetDatabase.SaveAssets();
        }
    }
}
