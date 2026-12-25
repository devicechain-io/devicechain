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
    /// The meeting room's tint as air: the room keeps the colour of its reported temperature, and when the damper is driven open a neutral-cool tone
    /// spreads over ceiling, walls and floor from the four ceiling outlets outward (<see cref="RoomAirLook"/>). Nothing is drawn in the room's space, so
    /// nothing falls on anyone. It takes over the material of the room's volume only; <see cref="CampusView"/> goes on setting the volume's colour.
    /// </summary>
    [DefaultExecutionOrder(60)]
    public sealed class RoomAir : MonoBehaviour
    {
        /// <summary>Far enough from an outlet to cover the farthest corner of the room.</summary>
        public const float FullReachM = 8f;
        const float SpreadMPerS = 3f;
        static readonly Color Cool = new Color(0.80f, 0.90f, 0.96f, 0.16f);

        TowerpulseLiveApp app;
        Renderer[] volume = new Renderer[0];
        Transform[] outlets = new Transform[0];
        MaterialPropertyBlock block;
        Material material;
        PlaneDevice device;
        int generation = -1;
        float reach, targetM, nextRead;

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

        void LateUpdate()
        {
            if (app == null || app.Plane == null) return;
            bool rebuilt = generation != app.Generation;          // a new plane (a seek, a still): show it as it is, without the spreading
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
                double target = 0;
                if (readings != null && readings.TryGetValue(Wire.Temp, out var temp) && readings.TryGetValue(Wire.Setpoint, out var set) && readings.TryGetValue(Wire.Damper, out var damper))
                    target = RoomAirLook.Reach(temp, set, damper);
                targetM = (float)target * FullReachM;
            }
            reach = rebuilt ? targetM : Mathf.MoveTowards(reach, targetM, SpreadMPerS * Time.deltaTime);
            foreach (var r in volume)
            {
                r.GetPropertyBlock(block);
                block.SetFloat("_Reach", reach);
                block.SetColor("_Cool", Cool);
                for (int i = 0; i < outlets.Length; i++) block.SetVector("_Outlet" + i, outlets[i].position);
                r.SetPropertyBlock(block);
            }
        }
    }
}
