// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Collections.Generic;
using UnityEngine;
using UnityEngine.Rendering;

namespace DeviceChain.Sitepulse.Visuals
{
    /// <summary>
    /// A machine's painted fleet number: the last two digits of its id ("SP-HL-0006" is "06"), set in
    /// relief digits from the fleet_digits model at each of the machine's <c>FleetNumber*</c> anchor
    /// nodes. The anchors and the faces they sit on come from <c>ArtSource/machines/hauler.py</c>
    /// (<c>fleet_numbers()</c>, also in <c>hauler_check.json</c> under <c>rig.fleet_numbers</c>); the
    /// digits from <c>ArtSource/props/build_props.py</c> (<c>fleet_digits</c>). A machine without
    /// anchors gets no number.
    ///
    /// The digits draw with the machine's full-detail level only (they join LOD0 of its
    /// <see cref="LODGroup"/>), and cast no shadow: they are paint, 1.5 mm proud.
    /// </summary>
    public static class FleetNumbers
    {
        /// <summary>Where the digits model is imported (the Editor fallback when no model is assigned).</summary>
        public const string DigitsAssetPath = "Assets/Sitepulse/Art/Models/Props/fleet_digits.glb";

        /// <summary>Centre-to-centre spacing of the digits, in digit heights (FLEET_DIGIT_PITCH in build_props.py).</summary>
        public const float Pitch = 0.80f;

        // Each anchor: the outward normal of the face the number is painted on and the direction the
        // digits' tops point, in the anchor's frame (identity at rest, so the truck's), and the digit
        // height in metres. The same numbers as hauler.py fleet_numbers(); change them there first.
        static readonly (string node, Vector3 normal, Vector3 up, float height)[] Anchors =
        {
            ("FleetNumberFront", new Vector3(0f, 0f, 1f), Vector3.up, 0.24f),
            ("FleetNumberLeft", new Vector3(-1f, 0f, 0f), Vector3.up, 0.60f),
            ("FleetNumberRight", new Vector3(1f, 0f, 0f), Vector3.up, 0.60f),
            // FleetNumberRear (the sloping underside of the tail overhang) is left unpainted: in the v2 test render its digits read
            // mirrored and upside down from a low rear camera. Its orientation needs fixing in hauler.py fleet_numbers() first.
        };

        /// <summary>The fleet number painted on machine <paramref name="machineId"/>: the last two digits of its id, or null if it ends in none.</summary>
        public static string NumberOf(string machineId)
        {
            if (string.IsNullOrEmpty(machineId)) return null;
            int start = machineId.Length;
            while (start > 0 && char.IsDigit(machineId[start - 1])) start--;
            var digits = machineId.Substring(start);
            if (digits.Length == 0) return null;
            return digits.Length >= 2 ? digits.Substring(digits.Length - 2) : "0" + digits;
        }

        /// <summary>
        /// Paint <paramref name="number"/> at every fleet-number anchor of <paramref name="machine"/>
        /// (a model built by <see cref="FleetRig.BuildMergedLod"/>), with glyphs from
        /// <paramref name="digitsModel"/> (its <c>Digit0_LOD0</c> .. <c>Digit9_LOD0</c> meshes). Call it
        /// before the machine's materials are swapped, so the digits get the same treatment. Returns
        /// the number of digits placed.
        /// </summary>
        public static int Paint(GameObject machine, GameObject digitsModel, string number)
        {
            if (machine == null || digitsModel == null || string.IsNullOrEmpty(number)) return 0;
            var glyphs = new Dictionary<char, (Mesh mesh, Material[] materials)>();
            foreach (var mf in digitsModel.GetComponentsInChildren<MeshFilter>(true))
            {
                var n = mf.gameObject.name;
                if (n.Length != 11 || !n.StartsWith("Digit", System.StringComparison.Ordinal)
                    || !n.EndsWith("_LOD0", System.StringComparison.Ordinal)) continue;
                var r = mf.GetComponent<MeshRenderer>();
                if (mf.sharedMesh != null && r != null) glyphs[n[5]] = (mf.sharedMesh, r.sharedMaterials);
            }

            var placed = new List<Renderer>();
            foreach (var (node, normal, up, height) in Anchors)
            {
                var anchor = FleetRig.Find(machine.transform, node);
                if (anchor == null) continue;
                // the glyphs read upright from their -Z, with their back face on z = 0: turn -Z outward
                var rot = Quaternion.LookRotation(-normal, up);
                for (int i = 0; i < number.Length; i++)
                {
                    if (!glyphs.TryGetValue(number[i], out var g)) continue;
                    var go = new GameObject(node + "_" + number[i]);
                    go.transform.SetParent(anchor, false);
                    go.transform.localRotation = rot;
                    go.transform.localPosition = rot * new Vector3((i - (number.Length - 1) * 0.5f) * Pitch * height, 0f, 0f);
                    go.transform.localScale = new Vector3(height, height, 1f);    // z stays 1: the relief is in metres
                    go.AddComponent<MeshFilter>().sharedMesh = g.mesh;
                    var mr = go.AddComponent<MeshRenderer>();
                    mr.sharedMaterials = g.materials;
                    mr.shadowCastingMode = ShadowCastingMode.Off;
                    placed.Add(mr);
                }
            }

            var group = machine.GetComponent<LODGroup>();
            if (group != null && placed.Count > 0)
            {
                var lods = group.GetLODs();
                if (lods.Length > 0)
                {
                    var near = new List<Renderer>(lods[0].renderers);
                    near.AddRange(placed);
                    lods[0].renderers = near.ToArray();
                    group.SetLODs(lods);
                }
            }
            return placed.Count;
        }
    }
}
