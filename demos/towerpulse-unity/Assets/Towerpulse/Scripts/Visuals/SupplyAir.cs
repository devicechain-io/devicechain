// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using UnityEngine;

namespace DeviceChain.Towerpulse.Visuals
{
    /// <summary>
    /// The meeting room's supply air, made visible: faint cool streaks falling from the four ceiling diffusers, as many as the damper position the room's
    /// controller REPORTS allows. At the everyday opening they can hardly be seen; when a boost drives the damper open the room visibly fills with air. A
    /// picture of one reading, like the turning fans: it decides nothing.
    /// </summary>
    public sealed class SupplyAir : MonoBehaviour
    {
        public const int Diffusers = 4;
        /// <summary>The most an ordinary day opens the damper to; more than this is a boost.</summary>
        public const float EverydayPct = 55f;
        const float EverydayRate = 3f, FullRate = 46f;

        ParticleSystem[] streams = new ParticleSystem[0];

        /// <summary>Streaks a second from each diffuser at a damper position.</summary>
        public static float Rate(double damperPct)
        {
            float d = Mathf.Clamp((float)damperPct, 0f, 100f);
            return d <= EverydayPct ? EverydayRate * d / EverydayPct : Mathf.Lerp(EverydayRate, FullRate, (d - EverydayPct) / (100f - EverydayPct));
        }

        public void Bind(Transform[] mouths)
        {
            foreach (var s in streams) if (s != null) Destroy(s.gameObject);
            var material = Resources.Load<Material>("SupplyAir");
            if (material == null) throw new System.InvalidOperationException("the supply air has no material (Resources/SupplyAir): rebuild the campus scene");
            streams = new ParticleSystem[mouths.Length];
            for (int i = 0; i < mouths.Length; i++)
            {
                var go = new GameObject("Air");
                go.transform.SetParent(mouths[i], false);
                go.transform.rotation = Quaternion.Euler(90f, 0f, 0f);     // a cone opens along its forward axis: down
                var ps = go.AddComponent<ParticleSystem>();
                ps.Stop(true, ParticleSystemStopBehavior.StopEmittingAndClear);
                ps.useAutoRandomSeed = false;
                ps.randomSeed = (uint)(41 + i);
                var main = ps.main;
                main.startLifetime = new ParticleSystem.MinMaxCurve(1.5f, 2.3f);
                main.startSpeed = new ParticleSystem.MinMaxCurve(0.9f, 1.5f);
                main.startSize = new ParticleSystem.MinMaxCurve(0.03f, 0.07f);
                main.startColor = new Color(0.72f, 0.90f, 1f, 0.5f);
                main.maxParticles = 160;
                var shape = ps.shape;
                shape.shapeType = ParticleSystemShapeType.Cone;
                shape.angle = 24f;
                shape.radius = 0.2f;
                var fade = ps.colorOverLifetime;
                fade.enabled = true;
                var g = new Gradient();
                g.SetKeys(new[] { new GradientColorKey(Color.white, 0f), new GradientColorKey(Color.white, 1f) },
                    new[] { new GradientAlphaKey(0f, 0f), new GradientAlphaKey(1f, 0.15f), new GradientAlphaKey(0.7f, 0.6f), new GradientAlphaKey(0f, 1f) });
                fade.color = g;
                var emission = ps.emission;
                emission.rateOverTime = 0f;
                var r = go.GetComponent<ParticleSystemRenderer>();
                r.sharedMaterial = material;
                r.renderMode = ParticleSystemRenderMode.Stretch;
                r.velocityScale = 0.32f;
                r.lengthScale = 1f;
                r.shadowCastingMode = UnityEngine.Rendering.ShadowCastingMode.Off;
                ps.Play();
                streams[i] = ps;
            }
        }

        public void Show(double damperPct)
        {
            foreach (var s in streams)
            {
                var e = s.emission;
                e.rateOverTime = Rate(damperPct);
            }
        }

        /// <summary>For a still: the air as it has been for a few seconds, not as it starts.</summary>
        public void Settle()
        {
            foreach (var s in streams)
            {
                s.Simulate(4f, true, true);
                s.Play();
            }
        }
    }
}
