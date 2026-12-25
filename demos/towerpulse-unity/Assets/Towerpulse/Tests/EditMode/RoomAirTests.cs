// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using DeviceChain.Towerpulse.Model;
using DeviceChain.Towerpulse.Story;
using NUnit.Framework;

namespace DeviceChain.Towerpulse.Tests
{
    public sealed class RoomAirTests
    {
        [Test]
        public void NothingSpreadsWhileTheDamperIsWithinItsEverydayTravel()
        {
            Assert.That(RoomAirLook.EverydayPct, Is.EqualTo(BuildingModel.NormalDamperCapPct));
            Assert.That(RoomAirLook.Reach(26.2, 24, 55), Is.EqualTo(0));
            Assert.That(RoomAirLook.Reach(23, 24, 20), Is.EqualTo(0));
        }

        [Test]
        public void AnOpenDamperSpreadsFurtherAsTheRoomComesDown()
        {
            double hot = RoomAirLook.Reach(26.25, 24, 100), cooler = RoomAirLook.Reach(25, 24, 100), there = RoomAirLook.Reach(24, 24, 100);
            Assert.That(hot, Is.GreaterThan(0).And.LessThan(cooler));
            Assert.That(cooler, Is.LessThan(there));
            Assert.That(there, Is.EqualTo(1).Within(1e-9));
            Assert.That(RoomAirLook.Reach(25, 24, 80), Is.LessThan(cooler));
        }

        [Test]
        public void AMissingReadingSpreadsNothing()
        {
            Assert.That(RoomAirLook.Reach(double.NaN, 24, 100), Is.EqualTo(0));
            Assert.That(RoomAirLook.Reach(25, double.NaN, 100), Is.EqualTo(0));
            Assert.That(RoomAirLook.Reach(25, 24, double.NaN), Is.EqualTo(0));
        }
    }
}
