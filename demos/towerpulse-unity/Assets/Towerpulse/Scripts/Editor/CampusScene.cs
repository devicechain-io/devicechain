// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Collections.Generic;
using System.IO;
using DeviceChain.Towerpulse.DevicePlane;
using DeviceChain.Towerpulse.Model;
using DeviceChain.Towerpulse.Story;
using DeviceChain.Towerpulse.Visuals;
using UnityEditor;
using UnityEditor.SceneManagement;
using UnityEngine;
using UnityEngine.Rendering;
using UnityEngine.Rendering.Universal;

namespace DeviceChain.Towerpulse.EditorTools
{
    /// <summary>
    /// Builds the campus scene from the art and the layout file: the buildings, the rooftop units and chillers, the furniture and every person the model could
    /// show (hidden until a zone reports someone there), late-afternoon lighting (the scripted day runs from about 14:00 to 16:30), the camera, and the one GameObject that runs the plane and the story. Nothing in the scene
    /// is hand-placed: rebuild it from the menu after the layout or the models change.
    /// </summary>
    public static class CampusScene
    {
        public const string ScenePath = "Assets/Towerpulse/Scenes/Towerpulse.unity";
        public const string ModelDir = "Assets/Towerpulse/Art/Models/";
        public const string LayoutPath = "Assets/Towerpulse/Data/campus_layout.json";
        public const string ShotsPath = "Assets/Towerpulse/Data/shots.json";
        public const string SkyPath = "Assets/Towerpulse/Scenes/Sky_Afternoon.mat";
        public const string SkyTexturePath = CampusMaterials.TextureDir + "sky_afternoon.png";
        public const string HorizonPath = "Assets/Towerpulse/Scenes/Horizon.mat";
        public const string VolumePath = "Assets/Towerpulse/Scenes/Afternoon_Volume.asset";

        static readonly Dictionary<string, GameObject> prefabs = new Dictionary<string, GameObject>();

        static GameObject Model(string name)
        {
            if (!prefabs.TryGetValue(name, out var go) || go == null) prefabs[name] = go = CampusPrefabs.Build(name);
            return go;
        }

        static GameObject Place(string model, string name, Transform parent, Vector3 pos, float yaw)
        {
            var inst = (GameObject)PrefabUtility.InstantiatePrefab(Model(model), parent);
            inst.name = name;
            inst.transform.localPosition = pos;
            inst.transform.localRotation = Quaternion.Euler(0, yaw, 0);
            return inst;
        }

        [MenuItem("Towerpulse/Create campus scene")]
        public static string Build()
        {
            prefabs.Clear();
            CampusMaterials.Begin();
            var scene = EditorSceneManager.NewScene(NewSceneSetup.EmptyScene, NewSceneMode.Single);
            var layout = AssetDatabase.LoadAssetAtPath<TextAsset>(LayoutPath);
            var shots = AssetDatabase.LoadAssetAtPath<TextAsset>(ShotsPath);
            var plan = CampusPlan.Parse(layout.text);

            var root = new GameObject("Campus").transform;
            Place(plan.GroundModel, "ground", root, Vector3.zero, 0);
            var buildings = new Dictionary<string, Transform>();
            foreach (var b in plan.Buildings)
                buildings[b.Id] = Place(b.Model, b.Id, root, new Vector3((float)b.X, (float)b.Y, (float)b.Z), 0).transform;
            foreach (var u in plan.RooftopUnits) Place(u.Model, u.Id, root, new Vector3((float)u.X, (float)u.Y, (float)u.Z), (float)u.Yaw);
            foreach (var u in plan.Chillers) Place(u.Model, u.Id, root, new Vector3((float)u.X, (float)u.Y, (float)u.Z), (float)u.Yaw);

            var scenery = new GameObject("Scenery").transform;
            scenery.SetParent(root, false);
            int placed = 0;
            foreach (var s in plan.Scenery)
            {
                var go = Place(s.Model, s.Model + "_" + placed, scenery, new Vector3((float)s.X, (float)s.Y, (float)s.Z), (float)s.Yaw);
                go.transform.localScale = new Vector3((float)s.ScaleX, (float)s.ScaleY, (float)s.ScaleZ);
                if (s.Model == "car") CampusMaterials.Repaint(go, placed);
                // the belt of trees and the town are there for the skyline: their shadows fall where no camera looks
                if (s.Model.StartsWith("block_") || (s.Model.StartsWith("tree_") && (s.Z > 44 || s.X < -56 || s.X > 64)))
                    foreach (var r in go.GetComponentsInChildren<Renderer>(true)) r.shadowCastingMode = ShadowCastingMode.Off;
                if (s.Model.StartsWith("person_")) CampusMaterials.Dress(go, placed);
                placed++;
            }

            var furniture = new GameObject("Furniture").transform;
            furniture.SetParent(root, false);
            int dressed = 3;
            foreach (var z in plan.Zones)
            {
                var b = plan.Building(z.Building);
                var origin = new Vector3((float)b.X, (float)(b.Y + z.FloorY), (float)b.Z);
                foreach (var f in z.Furniture)
                    Place(f.Prop, z.Id + "_" + f.Prop, furniture, origin + new Vector3((float)f.X, 0, (float)f.Z), (float)f.Yaw);

                // everyone the zone could show: a seat each, then standing room for a crowded meeting. Hidden until the zone reports them.
                var people = new GameObject("People_" + z.Id).transform;
                people.SetParent(root, false);
                int n = 0;
                foreach (var s in z.Seats)
                {
                    var p = Place("person_seated_" + "abacab"[(n + z.Floor) % 6], "Slot_" + n.ToString("00"), people, origin + new Vector3((float)s.X, 0, (float)s.Z), (float)s.Yaw);
                    CampusMaterials.Dress(p, dressed++);
                    p.SetActive(false);
                    n++;
                }
                if (z.Id == BuildingLayout.HotZone)
                {
                    var stand = CampusPlan.StandingSpots(z, TowerDay.MeetingPeople - z.Seats.Count);
                    int k = 0;
                    foreach (var s in stand)
                    {
                        var p = Place("person_standing_" + "dbacbdca"[k % 8], "Slot_" + n.ToString("00"), people, origin + new Vector3((float)s.X, 0, (float)s.Z), (float)s.Yaw);
                        CampusMaterials.Dress(p, dressed++);
                        p.SetActive(false);
                        n++; k++;
                    }
                }
            }

            Lighting(plan, root);
            var cam = Camera(shots);

            var host = new GameObject("Towerpulse");
            host.AddComponent<TowerpulseLiveApp>();
            var story = host.AddComponent<StoryApp>();
            story.Configure(layout, shots);
            var director = host.AddComponent<ShotDirector>();
            director.Configure(shots, cam);

            EditorSceneManager.SaveScene(scene, ScenePath);
            return ScenePath;
        }

        static Camera Camera(TextAsset shots)
        {
            var go = new GameObject("Main Camera") { tag = "MainCamera" };
            var cam = go.AddComponent<Camera>();
            cam.clearFlags = CameraClearFlags.Skybox;
            cam.nearClipPlane = 0.3f;
            cam.farClipPlane = 2500f;
            cam.fieldOfView = 38f;
            cam.allowHDR = true;
            var data = go.AddComponent<UniversalAdditionalCameraData>();
            data.renderPostProcessing = true;
            data.antialiasing = AntialiasingMode.SubpixelMorphologicalAntiAliasing;
            var res = ShotFile.Parse(shots.text);
            if (res.Ok)
            {
                res.List.TryPose(0, out var p, out _);
                go.transform.position = new Vector3((float)p.Px, (float)p.Py, (float)p.Pz);
                go.transform.rotation = Quaternion.LookRotation(new Vector3((float)p.Lx, (float)p.Ly, (float)p.Lz) - go.transform.position, Vector3.up);
                cam.fieldOfView = (float)p.Fov;
            }
            return cam;
        }

        // the sky's own horizon colour (textures.py), so the fog and the far ground end in it
        static readonly Color Haze = new Color(0.74f, 0.80f, 0.87f);

        static Material Sky()
        {
            // drawn by ArtSource/textures.py: fair-weather cloud, the sun where the light comes from, haze at and below the horizon
            var imp = (TextureImporter)AssetImporter.GetAtPath(SkyTexturePath);
            if (imp == null) throw new FileNotFoundException("the sky " + SkyTexturePath + " is missing: run ArtSource/textures.py");
            imp.sRGBTexture = true; imp.mipmapEnabled = false; imp.wrapModeU = TextureWrapMode.Repeat; imp.wrapModeV = TextureWrapMode.Clamp;
            imp.textureCompression = TextureImporterCompression.CompressedHQ;
            imp.SaveAndReimport();
            var sky = AssetDatabase.LoadAssetAtPath<Material>(SkyPath);
            if (sky == null)
            {
                sky = new Material(Shader.Find("Skybox/Panoramic"));
                AssetDatabase.CreateAsset(sky, SkyPath);
            }
            sky.shader = Shader.Find("Skybox/Panoramic");
            sky.SetTexture("_MainTex", AssetDatabase.LoadAssetAtPath<Texture2D>(SkyTexturePath));
            sky.SetFloat("_Mapping", 1f);
            sky.SetFloat("_ImageType", 0f);
            sky.EnableKeyword("_MAPPING_LATITUDE_LONGITUDE_LAYOUT");
            sky.SetFloat("_Exposure", 1f);
            EditorUtility.SetDirty(sky);
            return sky;
        }

        static void Lighting(CampusPlan plan, Transform root)
        {
            var sunGo = new GameObject("Sun (late afternoon)");
            sunGo.transform.rotation = Quaternion.Euler(27f, 38f, 0f);
            var sun = sunGo.AddComponent<Light>();
            sun.type = LightType.Directional;
            sun.color = new Color(1.0f, 0.84f, 0.66f);
            sun.intensity = 3.2f;
            sun.shadows = LightShadows.Soft;
            sun.shadowStrength = 0.8f;
            RenderSettings.sun = sun;

            // The sky is a plain vertical gradient from the zenith down to the haze colour the fog and the far ground end in, so there is no horizon
            // line to see: the procedural sky takes its tint from the sun's colour (a warm sun made the whole sky yellow-green).
            RenderSettings.skybox = Sky();
            RenderSettings.ambientMode = AmbientMode.Trilight;
            RenderSettings.ambientSkyColor = new Color(0.50f, 0.60f, 0.76f);
            RenderSettings.ambientEquatorColor = new Color(0.52f, 0.50f, 0.50f);
            RenderSettings.ambientGroundColor = new Color(0.30f, 0.29f, 0.27f);
            RenderSettings.fog = true;
            RenderSettings.fogMode = FogMode.Linear;
            RenderSettings.fogColor = Haze;
            RenderSettings.fogStartDistance = 70f;
            RenderSettings.fogEndDistance = 380f;
            Horizon(root);

            // warm interior light, a lamp a room, so the rooms read as lived in
            var lights = new GameObject("Interior lights").transform;
            lights.SetParent(root, false);
            foreach (var z in plan.Zones)
            {
                var b = plan.Building(z.Building);
                var go = new GameObject(z.Id + "-light");
                go.transform.SetParent(lights, false);
                go.transform.position = new Vector3((float)(b.X + z.CentreX), (float)(b.Y + z.FloorY + 1.9), (float)(b.Z + z.CentreZ));
                var l = go.AddComponent<Light>();
                l.type = LightType.Point;
                l.color = new Color(1.0f, 0.90f, 0.76f);
                l.range = 6f;
                l.intensity = 4f;
                l.shadows = LightShadows.None;
            }

            // one reflection of the campus and its sky, taken once as the player starts: what the glass and the metal show
            var probeGo = new GameObject("Campus reflection");
            probeGo.transform.SetParent(root, false);
            probeGo.transform.position = new Vector3(-1f, 9f, -20f);
            var probe = probeGo.AddComponent<ReflectionProbe>();
            probe.mode = UnityEngine.Rendering.ReflectionProbeMode.Realtime;
            probe.refreshMode = UnityEngine.Rendering.ReflectionProbeRefreshMode.OnAwake;
            probe.timeSlicingMode = UnityEngine.Rendering.ReflectionProbeTimeSlicingMode.NoTimeSlicing;
            probe.resolution = 256;
            probe.size = new Vector3(400f, 200f, 400f);
            probe.farClipPlane = 900f;

            var volumeGo = new GameObject("Afternoon volume");
            var volume = volumeGo.AddComponent<Volume>();
            volume.isGlobal = true;
            var profile = AssetDatabase.LoadAssetAtPath<VolumeProfile>(VolumePath);
            if (profile == null)
            {
                profile = ScriptableObject.CreateInstance<VolumeProfile>();
                AssetDatabase.CreateAsset(profile, VolumePath);
            }
            // set on every build, so a retune here is never skipped because the asset already exists
            if (!profile.TryGet(out Tonemapping tone)) tone = profile.Add<Tonemapping>();
            tone.mode.Override(TonemappingMode.ACES);
            if (!profile.TryGet(out Bloom bloom)) bloom = profile.Add<Bloom>();
            bloom.threshold.Override(1.0f);
            bloom.intensity.Override(0.25f);
            bloom.scatter.Override(0.6f);
            if (!profile.TryGet(out Vignette vig)) vig = profile.Add<Vignette>();
            vig.intensity.Override(0.1f);
            if (!profile.TryGet(out ColorAdjustments color)) color = profile.Add<ColorAdjustments>();
            color.postExposure.Override(0.25f);
            color.saturation.Override(6f);
            EditorUtility.SetDirty(profile);
            AssetDatabase.SaveAssets();
            volume.sharedProfile = profile;
        }

        // The ground model is finite; a plane far larger than the camera ever sees, fogged into the haze the sky ends in, keeps the campus from sitting on the edge of nothing.
        static void Horizon(Transform root)
        {
            var mat = AssetDatabase.LoadAssetAtPath<Material>(HorizonPath);
            if (mat == null)
            {
                mat = new Material(Shader.Find("Universal Render Pipeline/Lit"));
                AssetDatabase.CreateAsset(mat, HorizonPath);
            }
            mat.SetColor("_BaseColor", new Color(0.36f, 0.42f, 0.30f));
            mat.SetFloat("_Smoothness", 0f);
            mat.renderQueue = (int)RenderQueue.GeometryLast;        // last of the solid things: nearly all of it is behind something
            EditorUtility.SetDirty(mat);
            var plane = GameObject.CreatePrimitive(PrimitiveType.Plane);
            plane.name = "Horizon";
            plane.transform.SetParent(root, false);
            plane.transform.position = new Vector3(0, -0.3f, 0);   // under the lawn (-0.15) and the roads: above them it hides both
            plane.transform.localScale = new Vector3(900f, 1f, 900f);
            plane.GetComponent<Renderer>().sharedMaterial = mat;
            Object.DestroyImmediate(plane.GetComponent<Collider>());
        }

        [MenuItem("Towerpulse/Play campus scene")]
        public static void Play()
        {
            if (!File.Exists(ScenePath)) Build();
            EditorSceneManager.OpenScene(ScenePath);
            EditorApplication.EnterPlaymode();
        }
    }
}
