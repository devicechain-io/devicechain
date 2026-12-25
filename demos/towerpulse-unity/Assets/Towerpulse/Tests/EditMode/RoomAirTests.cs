// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using DeviceChain.Towerpulse.Story;
using NUnit.Framework;

namespace DeviceChain.Towerpulse.Tests
{
    public sealed class RoomAirTests
    {
        const double Set = 24, Limit = OfflinePreview.HotC;

        static void Same(Rgba actual, Rgba expected)
        {
            Assert.That(new[] { actual.R, actual.G, actual.B, actual.A }, Is.EqualTo(new[] { expected.R, expected.G, expected.B, expected.A }).Within(1e-5f));
        }

        [Test]
        public void AHotRoomIsWarmAllOver()
        {
            Assert.That(RoomAirLook.Reach(Limit + 0.25, Set, Limit), Is.EqualTo(0));
            Assert.That(RoomAirLook.Tint(Limit + 0.25, Set, Limit).B, Is.LessThan(RoomAirLook.AtLimit.B));
            Same(RoomAirLook.Tint(Limit + RoomAirLook.FarOverC, Set, Limit), RoomAirLook.FarOver);
        }

        [Test]
        public void NothingHasClearedWhileTheRoomIsAtItsComfortLimit()
        {
            Assert.That(RoomAirLook.Reach(Limit, Set, Limit), Is.EqualTo(0));
            Same(RoomAirLook.Tint(Limit, Set, Limit), RoomAirLook.AtLimit);
        }

        [Test]
        public void AComfortableRoomIsNeutralAllOver()
        {
            Assert.That(RoomAirLook.Reach(Set, Set, Limit), Is.EqualTo(1));
            Same(RoomAirLook.Tint(Set, Set, Limit), RoomAirLook.Comfortable);
            Same(RoomAirLook.Tint(Set - 2, Set, Limit), RoomAirLook.Comfortable);
        }

        [Test]
        public void TheTintMovesOnlyTheWayTheTemperatureDoes()
        {
            var last = RoomAirLook.Tint(22, Set, Limit);
            double reach = RoomAirLook.Reach(22, Set, Limit);
            for (int i = 1; i <= 160; i++)
            {
                double temp = 22 + i * 0.05;
                var c = RoomAirLook.Tint(temp, Set, Limit);
                double r = RoomAirLook.Reach(temp, Set, Limit);
                // warmer: never less covering, never bluer or greener, and the neutral tone never further spread
                Assert.That(c.A, Is.GreaterThanOrEqualTo(last.A - 1e-5f), "alpha at " + temp);
                Assert.That(c.G, Is.LessThanOrEqualTo(last.G + 1e-5f), "green at " + temp);
                Assert.That(c.B, Is.LessThanOrEqualTo(last.B + 1e-5f), "blue at " + temp);
                Assert.That(r, Is.LessThanOrEqualTo(reach), "reach at " + temp);
                last = c;
                reach = r;
            }
        }

        [Test]
        public void AMissingReadingOrLimitSpreadsNothing()
        {
            Assert.That(RoomAirLook.Reach(double.NaN, Set, Limit), Is.EqualTo(0));
            Assert.That(RoomAirLook.Reach(25, double.NaN, Limit), Is.EqualTo(0));
            Assert.That(RoomAirLook.Reach(25, Set, double.NaN), Is.EqualTo(0));
            Assert.That(RoomAirLook.Hotness(25, Set, Set), Is.NaN);
        }
    }
}
