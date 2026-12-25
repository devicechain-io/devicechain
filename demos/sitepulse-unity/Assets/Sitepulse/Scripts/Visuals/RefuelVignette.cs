// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System.Collections.Generic;
using UnityEngine;
using UnityEngine.Rendering;

namespace DeviceChain.Sitepulse.Visuals
{
    /// <summary>
    /// The refuel bay at work: when a haul truck stops in the bay, the fuel attendant walks over from the dispenser with the nozzle,
    /// reaches out and couples it, holds it while the tank fills, and when the truck leaves uncouples and walks back. While it stands
    /// there the attendant holds the
    /// dispenser's hose to the truck's fast-fill coupling; otherwise the attendant waits by the
    /// dispenser. The hose hangs from the dispenser's outlet to the attendant's hand and runs on to
    /// the coupling (the truck's <c>FuelCoupling</c> node). While it does, the truck's dust cap
    /// (<c>FuelCouplingCap</c>) is off and the dispenser's own hanging hose (<c>DispenserHose</c>)
    /// is hidden, so there is only ever one hose. Local presentation only, driven by where the
    /// preview choreography has put the truck.
    /// </summary>
    [ExecuteAlways]
    public sealed class RefuelVignette : MonoBehaviour, IQuarryEffect
    {
        public QuarryFleetPreview fleet;
        public QuarryTerrain terrain;
        [Tooltip("The fuel tank prop whose dispenser serves the bay.")]
        public Transform fuelTank;
        [Tooltip("The attendant (the worker prefab).")]
        public GameObject worker;
        public Material hoseMaterial;
        [Tooltip("The bay: where a truck stands to be fuelled (x, z).")]
        public Vector2 bay = new Vector2(-59.5f, -56.5f);

        // the dispenser's hose outlet, in the fuel tank prop's frame (ArtSource/props/build_props.py)
        static readonly Vector3 Outlet = new Vector3(-0.9f, 1.5f, 3.2f);
        // the haul truck's fast-fill coupling, in its frame: only for a model without a FuelCoupling node
        static readonly Vector3 Coupling = new Vector3(-1.5f, 1.36f, -0.2f);
        // the nodes the vignette works with (ArtSource/machines/hauler.py, ArtSource/props/build_props.py)
        const string CouplingNode = "FuelCoupling", CapNode = "FuelCouplingCap", DispenserHoseNode = "DispenserHose";
        // the attendant's hand holds the nozzle this far outboard of the coupling's mouth
        const float NozzleLength = 0.14f;

        FuelAttendant attendant;
        GameObject hose;
        // the walk between the dispenser and the truck's side, and the reach to the coupling (seconds)
        const float WalkS = 2.2f, ReachS = 0.9f;
        float walk, reach, stride;   // 0 at the dispenser .. 1 at the truck; 0 arm down .. 1 coupled; metres walked
        Vector3 serviceAt, couplingAt;
        Quaternion serviceFace;
        bool haveService;
        Mesh hoseMesh;
        Vector3 lastA, lastB, lastC;
        MachineRig served;
        Transform coupling, cap, dispenserHose;

        /// <summary>
        /// Live mode: the attendant serves whichever machine the task layer says is in its Refuelling state
        /// (<see cref="Servicing"/>), not whichever stands in the bay. Off (the default), as in the choreography,
        /// the truck standing in the bay is served.
        /// </summary>
        public bool drivenByState;

        /// <summary>The machine being refuelled right now (by rig name), or null. Read only when <see cref="drivenByState"/>.</summary>
        public string Servicing { get; set; }

        void OnEnable() => QuarryEffects.Active.Add(this);

        void OnDisable()
        {
            QuarryEffects.Active.Remove(this);
            Serve(null);
            ShowDispenserHose(true);
            if (attendant != null) DestroyImmediate(attendant.gameObject);
            if (hose != null) DestroyImmediate(hose);
            if (hoseMesh != null) DestroyImmediate(hoseMesh);
            attendant = null; hose = null;
        }

        void Update()
        {
            if (Application.isPlaying) Step(Time.deltaTime, false);
        }

        public void ClearParticles() { }

        public void Step(float dt, bool simulate)
        {
            if (fleet == null || fuelTank == null || worker == null || terrain == null || !terrain.Built) return;
            if (attendant == null)
            {
                attendant = FuelAttendant.Build(transform, worker);
                hose = new GameObject("Fuel hose") { hideFlags = HideFlags.DontSave };
                hose.transform.SetParent(transform, false);
                hoseMesh = new Mesh { name = "FuelHose", hideFlags = HideFlags.DontSave };
                lastA = lastB = new Vector3(float.NaN, 0f, 0f);
                hose.AddComponent<MeshFilter>().sharedMesh = hoseMesh;
                var mr = hose.AddComponent<MeshRenderer>();
                mr.sharedMaterial = hoseMaterial;
                mr.shadowCastingMode = ShadowCastingMode.On;
            }
            MachineRig truck = null;
            foreach (var m in fleet.Machines)
            {
                if (m.Kind != MachineKind.Hauler) continue;
                if (drivenByState)
                {
                    if (Servicing != null && m.name == Servicing) truck = m;
                    continue;
                }
                var p = m.transform.position;
                if (new Vector2(p.x - bay.x, p.z - bay.y).sqrMagnitude < 0.6f) truck = m;
            }
            var outlet = fuelTank.TransformPoint(Outlet);
            Serve(truck);
            // where the attendant waits: beside the dispenser, facing the bay
            var home = fuelTank.TransformPoint(new Vector3(0.4f, 0f, 3.6f));
            home.y = terrain.HeightAt(home.x, home.z);
            var homeFace = Quaternion.LookRotation(Vector3.ProjectOnPlane(fuelTank.forward, Vector3.up), Vector3.up);
            if (truck != null)
            {
                // at the truck's side, facing it, the nozzle on the coupling
                var tt = truck.transform;
                couplingAt = coupling != null ? coupling.position : tt.TransformPoint(Coupling);
                var outward = tt.right * (Vector3.Dot(couplingAt - tt.position, tt.right) < 0f ? -1f : 1f);
                serviceFace = Quaternion.LookRotation(Vector3.ProjectOnPlane(-outward, Vector3.up), Vector3.up);
                serviceAt = couplingAt + outward * (NozzleLength + 0.55f);
                serviceAt.y = terrain.HeightAt(serviceAt.x, serviceAt.z);
                haveService = true;
            }
            // walk over, then reach; on the way back, let go first, then walk
            var before = walk;
            if (truck != null)
            {
                if (walk < 1f) walk = Mathf.Min(1f, walk + dt / WalkS);
                else reach = Mathf.Min(1f, reach + dt / ReachS);
            }
            else
            {
                if (reach > 0f) reach = Mathf.Max(0f, reach - dt / (ReachS * 0.7f));
                else walk = Mathf.Max(0f, walk - dt / WalkS);
            }
            if (!haveService) { serviceAt = home; serviceFace = homeFace; couplingAt = home; }
            var e = walk * walk * (3f - 2f * walk);
            var feet = Vector3.Lerp(home, serviceAt, e);
            feet.y = terrain.HeightAt(feet.x, feet.z);
            var moving = walk > 0f && walk < 1f;
            stride += Mathf.Abs(walk - before) * Vector3.Distance(home, serviceAt);
            // facing: toward where it walks while walking, then the truck (or the bay) when there
            var heading = serviceAt - home; heading.y = 0f;
            var walkFace = heading.sqrMagnitude > 1e-4f ? Quaternion.LookRotation(truck != null ? heading : -heading, Vector3.up) : homeFace;
            // turning in the last stretch at either end: to the truck on arriving there, to the bay on arriving home
            var face = walk >= 1f ? serviceFace : walk <= 0f ? homeFace
                : walk > 0.85f ? Quaternion.Slerp(walkFace, serviceFace, Mathf.InverseLerp(0.85f, 1f, walk))
                : walk < 0.15f ? Quaternion.Slerp(walkFace, homeFace, Mathf.InverseLerp(0.15f, 0f, walk))
                : walkFace;
            // the hand: carried at the hip with the nozzle, then out to the coupling's mouth
            var r = reach * reach * (3f - 2f * reach);
            Vector3? hand = null;
            if (walk >= 1f && haveService)
            {
                var mouth = couplingAt + (serviceAt - couplingAt).normalized * NozzleLength;
                mouth.y = couplingAt.y;
                var rest = feet + face * new Vector3(0.32f, 0.95f, 0.25f);
                hand = Vector3.Lerp(rest, mouth, r);
            }
            attendant.Pose(feet, face, stride, moving, hand);
            var carrying = walk > 0f;
            hose.SetActive(carrying);
            ShowDispenserHose(!carrying);
            ShowCap(!(reach > 0.95f && truck != null));
            if (carrying)
            {
                // the nozzle goes into the coupling only once the hand is there
                var nozzle = reach > 0.95f ? couplingAt : attendant.Hand + face * new Vector3(0f, -0.05f, 0.18f);
                Hang(outlet, attendant.Hand, nozzle);
            }
            if (walk <= 0f && truck == null) haveService = false;
        }

        /// <summary>Switch to serving <paramref name="truck"/> (or none): the last truck's dust cap goes back on.</summary>
        void Serve(MachineRig truck)
        {
            if (truck == served) return;
            ShowCap(true);
            served = truck;
            coupling = truck != null ? FleetRig.Find(truck.transform, CouplingNode) : null;
            cap = truck != null ? FleetRig.Find(truck.transform, CapNode) : null;
        }

        void ShowCap(bool on)
        {
            if (cap != null && cap.gameObject.activeSelf != on) cap.gameObject.SetActive(on);
        }

        void ShowDispenserHose(bool on)
        {
            if (dispenserHose == null && fuelTank != null) dispenserHose = FleetRig.Find(fuelTank, DispenserHoseNode);
            if (dispenserHose != null && dispenserHose.gameObject.activeSelf != on) dispenserHose.gameObject.SetActive(on);
        }

        /// <summary>The hose: a tube hanging between a and b, sagging under its weight, then straight on to the coupling c.</summary>
        void Hang(Vector3 a, Vector3 b, Vector3 c)
        {
            if ((a - lastA).sqrMagnitude < 1e-6f && (b - lastB).sqrMagnitude < 1e-6f && (c - lastC).sqrMagnitude < 1e-6f
                && hoseMesh.vertexCount > 0) return;
            lastA = a;
            lastB = b;
            lastC = c;
            const int n = 20, sides = 6;
            const float r = 0.04f;
            float span = Vector3.Distance(a, b);
            float floor = Mathf.Min(terrain.HeightAt((a.x + b.x) / 2f, (a.z + b.z) / 2f) + r, Mathf.Min(a.y, b.y));
            var pts = new Vector3[n + 2];
            for (int i = 0; i <= n; i++)
            {
                float u = i / (float)n;
                var p = Vector3.Lerp(a, b, u);
                p.y = Mathf.Max(floor, p.y - 0.45f * span * 4f * u * (1f - u) * 0.5f);
                pts[i] = p;
            }
            pts[n + 1] = c;                     // the nozzle, from the hand into the coupling
            var v = new List<Vector3>();
            var nrm = new List<Vector3>();
            var tri = new List<int>();
            for (int i = 0; i <= n + 1; i++)
            {
                var dir = (pts[Mathf.Min(i + 1, n + 1)] - pts[Mathf.Max(i - 1, 0)]).normalized;
                var side = Vector3.Cross(dir, Vector3.up).normalized;
                if (side.sqrMagnitude < 1e-4f) side = Vector3.right;
                var up = Vector3.Cross(side, dir);
                for (int k = 0; k < sides; k++)
                {
                    float ang = k * Mathf.PI * 2f / sides;
                    var o = side * Mathf.Cos(ang) + up * Mathf.Sin(ang);
                    v.Add(transform.InverseTransformPoint(pts[i] + o * r));
                    nrm.Add(transform.InverseTransformDirection(o));
                    if (i < n + 1)
                    {
                        int k1 = (k + 1) % sides, b0 = i * sides;
                        tri.AddRange(new[] { b0 + k, b0 + sides + k, b0 + k1, b0 + k1, b0 + sides + k, b0 + sides + k1 });
                    }
                }
            }
            hoseMesh.Clear();
            hoseMesh.SetVertices(v);
            hoseMesh.SetNormals(nrm);
            hoseMesh.SetTriangles(tri, 0);
            hoseMesh.RecalculateBounds();
        }
    }
}
