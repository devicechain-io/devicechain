// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using DeviceChain.Towerpulse.DevicePlane;
using DeviceChain.Towerpulse.Model;
using DeviceChain.Towerpulse.Plane;
using DeviceChain.Towerpulse.Story;
using UnityEngine;

namespace DeviceChain.Towerpulse.Visuals
{
    /// <summary>
    /// The meeting room's tint as air: the room is coloured by its reported temperature against the comfort limit, and as it comes down the neutral-cool
    /// tone reaches ceiling, walls and floor from the four ceiling outlets outward (<see cref="RoomAirLook"/>). Nothing is drawn in the room's space, so
    /// nothing falls on anyone. It takes over the material of the room's volume only. With no known limit the colour <see cref="CampusView"/> set stands.
    /// </summary>
    [DefaultExecutionOrder(60)]
    public sealed class RoomAir : MonoBehaviour
    {
        /// <summary>Far enough from an outlet to cover the farthest corner of the room.</summary>
        public const float FullReachM = 8f;

        TowerpulseLiveApp app;
        Renderer[] volume = new Renderer[0];
        Transform[] outlets = new Transform[0];
        MaterialPropertyBlock block;
        Material material;
        PlaneDevice device;
        int generation = -1;
        float reach, nextRead;
        Color tint;
        bool known;

        public void Bind(TowerpulseLiveApp liveApp, Renderer[] roomVolume, Transform[] mouths)
        {
            var shader = Resources.Load<Shader>("RoomAir");
            if (shader == null) throw new System.InvalidOperationException("the room's air has no shader (Resources/RoomAir)");
            if (material == null) material = new Material(shader);
            app = liveApp;
            volume = roomVolume;
            outlets = mouths;
            block = new MaterialPropertyBlock();
            generation = -1;
            foreach (var r in volume) r.sharedMaterial = material;
        }

        static Color Of(Rgba c) { return new Color(c.R, c.G, c.B, c.A); }

        void LateUpdate()
        {
            if (app == null || app.Plane == null) return;
            bool rebuilt = generation != app.Generation;          // a new plane (a seek, a still)
            if (rebuilt)
            {
                generation = app.Generation;
                device = OfflinePreview.ByLayout(app.Plane, BuildingLayout.HotZone);
            }
            // the reading is asked for as often as the view asks, not every frame: each ask builds a new set of values
            if (rebuilt || Time.unscaledTime >= nextRead)
            {
                nextRead = Time.unscaledTime + 1f / CampusView.RefreshHz;
                var readings = Readings.For(app.Plane.Model, device);
                double temp = double.NaN, set = double.NaN, limit = app.ComfortLimitC;
                if (readings != null && readings.TryGetValue(Wire.Temp, out var t) && readings.TryGetValue(Wire.Setpoint, out var s)) { temp = t; set = s; }
                known = !double.IsNaN(RoomAirLook.Hotness(temp, set, limit));
                reach = (float)RoomAirLook.Reach(temp, set, limit) * FullReachM;
                if (known) tint = Of(RoomAirLook.Tint(temp, set, limit));
            }
            foreach (var r in volume)
            {
                r.GetPropertyBlock(block);
                if (known)
                {
                    block.SetColor(CampusView.BaseColorProperty, tint);
                    block.SetColor(CampusView.EmissiveProperty, Color.black);
                }
                block.SetFloat("_Reach", reach);
                block.SetColor("_Cool", Of(RoomAirLook.Comfortable));
                for (int i = 0; i < outlets.Length; i++) block.SetVector("_Outlet" + i, outlets[i].position);
                r.SetPropertyBlock(block);
            }
        }
    }
}
