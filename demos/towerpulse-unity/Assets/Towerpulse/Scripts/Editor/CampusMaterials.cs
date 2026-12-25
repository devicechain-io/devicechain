// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.IO;
using UnityEditor;
using UnityEngine;
using UnityEngine.Rendering;

namespace DeviceChain.Towerpulse.EditorTools
{
    /// <summary>
    /// The project's own materials, one per material name in the models (the names are the palette in ArtSource/towerpulse_kit.py). A name listed here gets a
    /// patterned surface, glass or leaves; any other keeps the colour and finish the model gives it. Rebuilt with the scene, so the code is the source.
    /// </summary>
    public static class CampusMaterials
    {
        public const string Dir = "Assets/Towerpulse/Art/Materials/";
        public const string TextureDir = "Assets/Towerpulse/Art/Textures/";
        const string AirPath = "Assets/Towerpulse/Resources/SupplyAir.mat";
        /// <summary>The lamps keep the imported material: CampusView drives its colour through the glTF property names.</summary>
        const string Lamp = "M_Light_Warm";

        // colours are linear, as in the kit's palette
        sealed class Surface
        {
            public Vector3 A, B;
            public string Map;
            public float Size = 1, Bump = 1, Smooth = 0.15f, SmoothVar, Metallic, Macro, MacroSize = 40;
            public bool Object, Matte;
        }

        static Vector3 C(float r, float g, float b) { return new Vector3(r, g, b); }

        static readonly Dictionary<string, Surface> Surfaces = new Dictionary<string, Surface>
        {
            { "M_Lawn", new Surface { A = C(0.140f, 0.200f, 0.055f), B = C(0.050f, 0.088f, 0.024f), Map = "grass", Size = 3.1f, Bump = 2.0f, Smooth = 0.05f, Macro = 1f, MacroSize = 38, Matte = true } },
            { "M_Hedge", new Surface { A = C(0.075f, 0.125f, 0.030f), B = C(0.012f, 0.028f, 0.008f), Map = "grass", Size = 1.3f, Bump = 3f, Smooth = 0.05f, Matte = true } },
            { "M_Paving_Light", new Surface { A = C(0.50f, 0.47f, 0.42f), B = C(0.20f, 0.185f, 0.165f), Map = "paving", Size = 2.4f, Bump = 1.2f, Smooth = 0.18f, SmoothVar = 0.12f, Macro = 0.25f, MacroSize = 23 } },
            { "M_Paving_Dark", new Surface { A = C(0.27f, 0.26f, 0.245f), B = C(0.12f, 0.115f, 0.11f), Map = "paving", Size = 1.6f, Bump = 1.2f, Smooth = 0.16f, SmoothVar = 0.1f, Macro = 0.3f, MacroSize = 19, Matte = true } },
            { "M_Asphalt", new Surface { A = C(0.085f, 0.086f, 0.088f), B = C(0.034f, 0.035f, 0.037f), Map = "asphalt", Size = 2.7f, Bump = 0.7f, Smooth = 0.12f, Macro = 0.5f, MacroSize = 31, Matte = true } },
            { "M_Gravel", new Surface { A = C(0.44f, 0.40f, 0.35f), B = C(0.12f, 0.11f, 0.095f), Map = "asphalt", Size = 0.9f, Bump = 2.2f, Smooth = 0.08f, Matte = true } },
            { "M_Kerb", new Surface { A = C(0.40f, 0.395f, 0.37f), B = C(0.22f, 0.215f, 0.20f), Map = "concrete", Size = 2.2f, Bump = 0.4f, Matte = true } },
            { "M_Concrete", new Surface { A = C(0.44f, 0.425f, 0.39f), B = C(0.25f, 0.24f, 0.22f), Map = "concrete", Size = 3.7f, Bump = 0.35f, Smooth = 0.2f } },
            { "M_Concrete_Dark", new Surface { A = C(0.20f, 0.20f, 0.195f), B = C(0.11f, 0.11f, 0.105f), Map = "concrete", Size = 3.7f, Bump = 0.35f } },
            { "M_Pad_Concrete", new Surface { A = C(0.34f, 0.335f, 0.315f), B = C(0.155f, 0.15f, 0.14f), Map = "concrete", Size = 2.6f, Bump = 0.6f } },
            { "M_Roofing", new Surface { A = C(0.20f, 0.20f, 0.20f), B = C(0.095f, 0.097f, 0.10f), Map = "asphalt", Size = 1.9f, Bump = 0.8f, Macro = 0.4f, MacroSize = 17, Matte = true } },
            { "M_Brick", new Surface { A = C(0.37f, 0.155f, 0.085f), B = C(0.135f, 0.085f, 0.065f), Map = "brick", Size = 0.9f, Bump = 1.3f, Smooth = 0.1f, Macro = 0.15f, MacroSize = 9 } },
            { "M_Carpet", new Surface { A = C(0.21f, 0.23f, 0.25f), B = C(0.075f, 0.085f, 0.10f), Map = "carpet", Size = 1f, Bump = 0.25f, Smooth = 0f } },
            { "M_Floor_Oak", new Surface { A = C(0.50f, 0.31f, 0.165f), B = C(0.185f, 0.10f, 0.045f), Map = "wood", Size = 1.2f, Bump = 0.35f, Smooth = 0.42f, SmoothVar = 0.1f } },
            { "M_Floor_Vinyl", new Surface { A = C(0.38f, 0.40f, 0.40f), B = C(0.27f, 0.29f, 0.295f), Map = "concrete", Size = 1.4f, Bump = 0f, Smooth = 0.45f } },
            { "M_Ceiling_Tile", new Surface { A = C(0.74f, 0.74f, 0.71f), B = C(0.28f, 0.28f, 0.27f), Map = "ceiling", Size = 1.2f, Bump = 0.5f, Smooth = 0f } },
            { "M_Plaster_Warm", new Surface { A = C(0.66f, 0.635f, 0.58f), B = C(0.53f, 0.505f, 0.455f), Map = "concrete", Size = 2.9f, Bump = 0.12f, Smooth = 0.1f } },
            { "M_Wood_Light", new Surface { A = C(0.52f, 0.335f, 0.18f), B = C(0.25f, 0.145f, 0.07f), Map = "wood", Size = 1.2f, Bump = 0.1f, Smooth = 0.35f, Object = true } },
            { "M_Wood_Dark", new Surface { A = C(0.19f, 0.115f, 0.065f), B = C(0.06f, 0.035f, 0.02f), Map = "wood", Size = 1.2f, Bump = 0.25f, Smooth = 0.3f, Object = true } },
            { "M_Coil", new Surface { A = C(0.30f, 0.30f, 0.30f), B = C(0.022f, 0.023f, 0.025f), Map = "coil", Size = 0.55f, Bump = 0.8f, Smooth = 0.4f, Metallic = 0.4f, Object = true } },
            { "M_Unit_Grey", new Surface { A = C(0.50f, 0.51f, 0.505f), B = C(0.37f, 0.38f, 0.375f), Map = "concrete", Size = 2.3f, Bump = 0.05f, Smooth = 0.42f, Object = true } },
            { "M_Elevation", new Surface { A = C(0.42f, 0.395f, 0.35f), B = C(0.085f, 0.11f, 0.135f), Map = "elevation", Size = 14.4f, Bump = 0f, Smooth = 0.3f, SmoothVar = -0.4f, Matte = true } },
            { "M_Elevation_Brick", new Surface { A = C(0.27f, 0.145f, 0.10f), B = C(0.075f, 0.09f, 0.105f), Map = "elevation", Size = 14.4f, Bump = 0f, Smooth = 0.3f, SmoothVar = -0.4f, Matte = true } },
            { "M_Elevation_Glass", new Surface { A = C(0.40f, 0.43f, 0.45f), B = C(0.05f, 0.085f, 0.115f), Map = "elevation", Size = 14.4f, Bump = 0f, Smooth = 0.45f, SmoothVar = -0.6f, Matte = true } },
            { "M_Fabric_Charcoal", new Surface { A = C(0.085f, 0.095f, 0.11f), B = C(0.025f, 0.028f, 0.034f), Map = "carpet", Size = 0.5f, Bump = 0.3f, Smooth = 0f, Object = true } },
            { "M_Sofa_Rust", new Surface { A = C(0.44f, 0.165f, 0.075f), B = C(0.19f, 0.065f, 0.03f), Map = "carpet", Size = 0.5f, Bump = 0.3f, Smooth = 0f, Object = true } },
        };

        static readonly Vector3[] Shirts =
        {
            C(0.62f, 0.62f, 0.60f), C(0.055f, 0.12f, 0.26f), C(0.24f, 0.36f, 0.52f), C(0.36f, 0.065f, 0.05f), C(0.10f, 0.105f, 0.115f),
            C(0.13f, 0.20f, 0.11f), C(0.50f, 0.40f, 0.26f), C(0.38f, 0.42f, 0.44f), C(0.44f, 0.21f, 0.045f), C(0.17f, 0.075f, 0.16f),
        };
        static readonly Vector3[] Trousers = { C(0.022f, 0.03f, 0.06f), C(0.09f, 0.09f, 0.095f), C(0.02f, 0.02f, 0.022f), C(0.24f, 0.18f, 0.105f), C(0.045f, 0.075f, 0.14f) };
        static readonly Vector3[] Skins = { C(0.60f, 0.38f, 0.27f), C(0.42f, 0.245f, 0.16f), C(0.22f, 0.115f, 0.068f), C(0.095f, 0.048f, 0.03f), C(0.68f, 0.45f, 0.34f) };
        static readonly Vector3[] Hairs = { C(0.010f, 0.008f, 0.007f), C(0.045f, 0.022f, 0.012f), C(0.16f, 0.085f, 0.035f), C(0.26f, 0.25f, 0.24f), C(0.014f, 0.011f, 0.010f) };
        static readonly Vector3[] Paints = { C(0.50f, 0.51f, 0.52f), C(0.022f, 0.024f, 0.028f), C(0.20f, 0.21f, 0.22f), C(0.62f, 0.62f, 0.60f), C(0.022f, 0.065f, 0.17f), C(0.26f, 0.018f, 0.016f), C(0.10f, 0.125f, 0.11f) };

        static readonly Dictionary<string, Material> done = new Dictionary<string, Material>();

        public static void Begin()
        {
            done.Clear();
            Directory.CreateDirectory(Dir);
            Directory.CreateDirectory(Path.GetDirectoryName(AirPath));
            foreach (var path in Directory.GetFiles(TextureDir, "*.png"))
            {
                var name = Path.GetFileNameWithoutExtension(path);
                if (name == "sky_afternoon") continue;
                var imp = (TextureImporter)AssetImporter.GetAtPath(TextureDir + name + ".png");
                bool leaves = name == "leaves";
                imp.sRGBTexture = leaves;
                imp.alphaIsTransparency = leaves;
                imp.mipMapsPreserveCoverage = leaves;
                imp.alphaTestReferenceValue = 0.45f;
                imp.mipmapEnabled = true;
                imp.wrapMode = leaves ? TextureWrapMode.Clamp : TextureWrapMode.Repeat;
                imp.anisoLevel = leaves ? 1 : 6;
                imp.textureCompression = TextureImporterCompression.CompressedHQ;
                imp.SaveAndReimport();
            }
            Save(new Material(Need("Towerpulse/Supply Air")), AirPath);
        }

        static Shader Need(string name)
        {
            var s = Shader.Find(name);
            if (s == null) throw new InvalidOperationException("the shader \"" + name + "\" is missing");
            return s;
        }

        static Color Lin(Vector3 c) { return new Color(c.x, c.y, c.z, 1f).gamma; }

        // an asset that exists keeps its identity (its .meta), so a rebuild changes a file only where a value changed
        static Material Save(Material m, string path)
        {
            var old = AssetDatabase.LoadAssetAtPath<Material>(path);
            m.name = Path.GetFileNameWithoutExtension(path);
            if (old == null)
            {
                AssetDatabase.CreateAsset(m, path);
                return m;
            }
            EditorUtility.CopySerialized(m, old);
            UnityEngine.Object.DestroyImmediate(m);
            EditorUtility.SetDirty(old);
            return old;
        }

        /// <summary>The project's material for one of a model's.</summary>
        public static Material For(Material source)
        {
            if (source == null) throw new ArgumentNullException(nameof(source), "a model has a surface with no material");
            var name = source.name;
            if (name == Lamp) return source;
            if (done.TryGetValue(name, out var m)) return m;
            if (name == "M_ZoneTint") m = new Material(Need("Towerpulse/Zone Glow"));
            else if (name == "M_Leaves") m = Leaves();
            else if (name == "M_Glass") m = Glass(new Color(0.16f, 0.23f, 0.26f, 0.34f));
            else if (name == "M_Glass_Clear") m = Glass(new Color(0.72f, 0.84f, 0.85f, 0.07f));
            else if (Surfaces.TryGetValue(name, out var s)) m = Patterned(s);
            else m = Plain(source);
            return done[name] = Save(m, Dir + name + ".mat");
        }

        static Material Patterned(Surface s)
        {
            var map = AssetDatabase.LoadAssetAtPath<Texture2D>(TextureDir + s.Map + ".png");
            if (map == null) throw new FileNotFoundException("the pattern " + s.Map + ".png is missing: run ArtSource/textures.py");
            var m = new Material(Need("Towerpulse/Campus Surface"));
            m.SetColor("_ColorA", Lin(s.A));
            m.SetColor("_ColorB", Lin(s.B));
            m.SetTexture("_Map", map);
            m.SetFloat("_Size", s.Size);
            m.SetFloat("_Bump", s.Bump);
            m.SetFloat("_Smooth", s.Smooth);
            m.SetFloat("_SmoothVar", s.SmoothVar);
            m.SetFloat("_Metallic", s.Metallic);
            m.SetFloat("_Macro", s.Macro);
            m.SetFloat("_MacroSize", s.MacroSize);
            m.SetFloat("_ObjectSpace", s.Object ? 1 : 0);
            m.SetFloat("_Matte", s.Matte ? 1 : 0);
            if (s.Matte) m.EnableKeyword("_MATTE");
            return m;
        }

        static Material Lit(Color colour, float smooth, float metallic)
        {
            var m = new Material(Need("Universal Render Pipeline/Lit"));
            m.SetColor("_BaseColor", colour);
            m.SetFloat("_Smoothness", smooth);
            m.SetFloat("_Metallic", metallic);
            return m;
        }

        static Material Plain(Material source)
        {
            var m = Lit(source.GetColor("baseColorFactor"), 1f - source.GetFloat("roughnessFactor"), source.GetFloat("metallicFactor"));
            var glow = source.HasProperty("emissiveFactor") ? source.GetColor("emissiveFactor") : Color.black;
            if (glow.maxColorComponent > 0.01f)
            {
                m.EnableKeyword("_EMISSION");
                m.globalIlluminationFlags = MaterialGlobalIlluminationFlags.None;
                m.SetColor("_EmissionColor", glow);
            }
            return m;
        }

        static Material Glass(Color colour)
        {
            var m = Lit(colour, 0.93f, 0f);
            m.SetFloat("_Surface", 1f);
            m.SetFloat("_Blend", 0f);
            m.SetFloat("_BlendModePreserveSpecular", 1f);
            m.SetFloat("_SrcBlend", (float)BlendMode.One);
            m.SetFloat("_DstBlend", (float)BlendMode.OneMinusSrcAlpha);
            m.SetFloat("_SrcBlendAlpha", (float)BlendMode.One);
            m.SetFloat("_DstBlendAlpha", (float)BlendMode.OneMinusSrcAlpha);
            m.SetFloat("_ZWrite", 0f);
            m.SetFloat("_SpecularHighlights", 0f);              // the room lamps would each leave a white dot on every pane
            m.EnableKeyword("_SPECULARHIGHLIGHTS_OFF");
            m.EnableKeyword("_SURFACE_TYPE_TRANSPARENT");
            m.EnableKeyword("_ALPHAPREMULTIPLY_ON");
            m.SetOverrideTag("RenderType", "Transparent");
            m.renderQueue = (int)RenderQueue.Transparent;
            m.SetShaderPassEnabled("ShadowCaster", false);
            return m;
        }

        static Material Leaves()
        {
            var m = new Material(Need("Towerpulse/Leaves"));
            m.SetTexture("_BaseMap", AssetDatabase.LoadAssetAtPath<Texture2D>(TextureDir + "leaves.png"));
            m.SetColor("_Tint", Lin(C(0.92f, 0.92f, 0.84f)));
            return m;
        }

        static Material Variant(string name, Vector3 colour, float smooth, float metallic)
        {
            if (done.TryGetValue(name, out var m)) return m;
            return done[name] = Save(Lit(Lin(colour), smooth, metallic), Dir + name + ".mat");
        }

        static void Swap(GameObject go, string from, Material to)
        {
            foreach (var r in go.GetComponentsInChildren<Renderer>(true))
            {
                var ms = r.sharedMaterials;
                bool hit = false;
                for (int i = 0; i < ms.Length; i++) if (ms[i] != null && ms[i].name == from) { ms[i] = to; hit = true; }
                if (hit) r.sharedMaterials = ms;
            }
        }

        /// <summary>Clothes, skin and hair for the n-th person: each list has its own stride, so neighbours differ and the crowd does not cycle.</summary>
        public static void Dress(GameObject person, int n)
        {
            int s = n * 7 % Shirts.Length, t = n * 3 % Trousers.Length, k = (n * 2 + n / 5) % Skins.Length, h = (n * 3 + n / 7) % Hairs.Length;
            Swap(person, "M_Shirt_Teal", Variant("M_Wear_Shirt_" + s, Shirts[s], 0.08f, 0f));
            Swap(person, "M_Trousers_Navy", Variant("M_Wear_Trousers_" + t, Trousers[t], 0.08f, 0f));
            Swap(person, "M_Skin_A", Variant("M_Wear_Skin_" + k, Skins[k], 0.28f, 0f));
            Swap(person, "M_Hair_Dark", Variant("M_Wear_Hair_" + h, Hairs[h], 0.3f, 0f));
        }

        public static void Repaint(GameObject car, int n)
        {
            int k = n * 5 % Paints.Length;
            Swap(car, "M_Car_Paint", Variant("M_Paint_" + k, Paints[k], 0.78f, 0.35f));
        }
    }
}
