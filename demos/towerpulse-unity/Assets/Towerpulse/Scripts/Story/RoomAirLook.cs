// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;

namespace DeviceChain.Towerpulse.Story
{
    /// <summary>
    /// How far the neutral-cool tone has spread from the meeting room's ceiling outlets, 0 (nowhere) to 1 (the whole room), from the damper position, the
    /// temperature and the setpoint the room REPORTED. A display mapping only, like <see cref="TintRamp"/>: nothing spreads while the damper is within its
    /// everyday travel, and past that it spreads further as the damper opens and as the room comes down towards its setpoint.
    /// </summary>
    public static class RoomAirLook
    {
        /// <summary>The most an ordinary day opens the damper to; more than this is a boost.</summary>
        public const double EverydayPct = 55.0;
        /// <summary>The warmth (<see cref="TintRamp.Warmth"/>) at which the room has not begun to cool: the amber end of the ramp.</summary>
        public const double HotWarmth = 0.45;
        const double Start = 0.25;

        public static double Reach(double tempC, double setpointC, double damperPct)
        {
            double w = TintRamp.Warmth(tempC, setpointC);
            if (double.IsNaN(w) || double.IsNaN(damperPct)) return 0;
            double open = Math.Max(0, Math.Min(1, (damperPct - EverydayPct) / (100 - EverydayPct)));
            double cooled = 1 - Math.Max(0, Math.Min(1, w / HotWarmth));
            return open * (Start + (1 - Start) * cooled);
        }
    }
}
