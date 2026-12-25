// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;

namespace DeviceChain.Towerpulse.Story
{
    /// <summary>
    /// The meeting room's tint, from the temperature and setpoint the room REPORTED and the comfort limit the story shows beside them. A display mapping
    /// only, like <see cref="TintRamp"/>: warm at the limit and above, neutral-cool at the setpoint and below, and in between as far along as the
    /// temperature is. Nothing but the temperature moves it, so it cannot clear before the number beside it does.
    /// </summary>
    public static class RoomAirLook
    {
        public static readonly Rgba Comfortable = new Rgba(0.80f, 0.90f, 0.96f, 0.16f);
        public static readonly Rgba AtLimit = new Rgba(0.90f, 0.57f, 0.05f, 0.47f);
        public static readonly Rgba FarOver = new Rgba(0.96f, 0.03f, 0.01f, 0.68f);
        /// <summary>This far over the limit the room is as red as it gets.</summary>
        public const double FarOverC = 3.0;

        /// <summary>0 at the setpoint or below, 1 at the limit or above; NaN when a value is missing or the limit is not above the setpoint.</summary>
        public static double Hotness(double tempC, double setpointC, double limitC)
        {
            if (double.IsNaN(tempC) || double.IsNaN(setpointC) || double.IsNaN(limitC) || !(limitC > setpointC)) return double.NaN;
            return Math.Max(0, Math.Min(1, (tempC - setpointC) / (limitC - setpointC)));
        }

        /// <summary>The room's colour. Call it only where <see cref="Hotness"/> is a number.</summary>
        public static Rgba Tint(double tempC, double setpointC, double limitC)
        {
            var within = Rgba.Lerp(Comfortable, AtLimit, (float)Hotness(tempC, setpointC, limitC));
            return tempC <= limitC ? within : Rgba.Lerp(within, FarOver, (float)((tempC - limitC) / FarOverC));
        }

        /// <summary>How far the neutral-cool tone has spread from the ceiling outlets, 0 (nowhere, at the limit) to 1 (the whole room, comfortable).</summary>
        public static double Reach(double tempC, double setpointC, double limitC)
        {
            double h = Hotness(tempC, setpointC, limitC);
            return double.IsNaN(h) ? 0 : 1 - h;
        }
    }
}
