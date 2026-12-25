// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Text.Json;
using System.Threading.Tasks;
using DeviceChain.Sdk.Ingest;
using DeviceChain.Sdk.Transport;
using Xunit;

namespace DeviceChain.Sdk.Tests;

public class DeviceEventPublisherTests
{
    private static DeviceEventPublisher Publisher(StubHandler handler)
    {
        var http = new HttpClient(handler);
        return new DeviceEventPublisher(http, new Uri("https://ingress.local"), "dc", "acme");
    }

    public static TheoryData<string, int, bool, bool> AgeBoundaries()
    {
        using var fixtures = JsonDocument.Parse(File.ReadAllText(Path.Combine(AppContext.BaseDirectory, "age-boundaries.json")));
        var cases = new TheoryData<string, int, bool, bool>();
        foreach (JsonElement fixture in fixtures.RootElement.EnumerateArray())
        {
            string name = fixture.GetProperty("name").GetString()!;
            int ageSeconds = fixture.GetProperty("ageSeconds").GetInt32();
            bool accepts = fixture.GetProperty("sdkAccepts").GetBoolean();
            cases.Add(name, ageSeconds, accepts, false);
            cases.Add(name, ageSeconds, accepts, true);
        }
        return cases;
    }

    [Theory]
    [MemberData(nameof(AgeBoundaries))]
    public async Task TelemetryAgeMatchesSharedBoundaries(string name, int ageSeconds, bool accepts, bool location)
    {
        var now = new DateTimeOffset(2026, 10, 1, 0, 0, 0, TimeSpan.Zero);
        DateTimeOffset occurred = now.AddSeconds(-ageSeconds).ToOffset(TimeSpan.FromHours(2));
        var handler = new StubHandler((_, _) => (HttpStatusCode.Accepted, ""));
        using var http = new HttpClient(handler);
        var carrier = new HttpDeviceEventCarrier(new HttpClientTransport(http), new Uri("https://ingress.local"), "dc", "acme");
        var publisher = new DeviceEventPublisher(carrier, () => now);
        Task Emit() => location
            ? publisher.EmitLocationAsync("dev-1", "cred-9", new LocationFix(1, 2), occurred)
            : publisher.EmitMeasurementsAsync("dev-1", "cred-9", new Dictionary<string, double> { ["t"] = 1 }, occurred);

        if (!accepts)
        {
            var error = await Assert.ThrowsAsync<ArgumentOutOfRangeException>("occurredTime", Emit);
            Assert.Contains("365 days and 23 hours", error.Message);
            Assert.Empty(handler.Calls);
            return;
        }

        await Emit();
        using var body = JsonDocument.Parse(Assert.Single(handler.Calls).Body);
        string expected = occurred.UtcDateTime.ToString("O", CultureInfo.InvariantCulture);
        Assert.True(expected == body.RootElement.GetProperty("occurredTime").GetString(), name);
        Assert.Equal(expected, body.RootElement.GetProperty("payload").GetProperty("entries")[0].GetProperty("occurredTime").GetString());
    }

    [Fact]
    public async Task Emits_the_device_plane_JsonEvent_shape_to_the_instance_tenant_path()
    {
        var handler = new StubHandler((_, _) => (HttpStatusCode.Accepted, ""));
        DeviceEventPublisher pub = Publisher(handler);
        var occurred = new DateTimeOffset(DateTime.UtcNow.Date.AddHours(12));

        await pub.EmitMeasurementsAsync(
            "dev-1", "cred-9",
            new Dictionary<string, double> { ["temperature"] = 21.5 },
            occurred);

        StubHandler.Call call = Assert.Single(handler.Calls);
        Assert.Equal("/dc/acme/events", call.Path);
        Assert.Contains("\"device\":\"dev-1\"", call.Body);
        Assert.Contains("\"eventType\":\"Measurement\"", call.Body);
        Assert.Contains("\"credentialType\":\"ACCESS_TOKEN\"", call.Body);
        Assert.Contains("\"credentialId\":\"cred-9\"", call.Body);
        Assert.Contains("\"temperature\":\"21.5\"", call.Body); // invariant string value
        string date = occurred.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture);
        Assert.Contains($"\"occurredTime\":\"{date}T12:00:00.0000000Z\"", call.Body);
        // No credential SECRET is sent (a token device presents type+id only).
        Assert.DoesNotContain("credentialSecret", call.Body);
    }

    // A base event is keyed by (tenant, device, event_type, occurred_time). While this SDK
    // emitted whole seconds, a device sampling faster than 1 Hz published two readings under
    // one identical key and the platform silently discarded the second envelope — with a 202
    // returned to the device either way. The emitted timestamp is therefore part of the
    // correctness contract, not a display detail.
    [Fact]
    public async Task Emits_sub_second_precision_so_two_readings_in_one_second_stay_distinct()
    {
        var handler = new StubHandler((_, _) => (HttpStatusCode.Accepted, ""));
        DeviceEventPublisher pub = Publisher(handler);

        var baseline = new DateTimeOffset(DateTime.UtcNow.Date.AddHours(12));
        DateTimeOffset first = baseline.AddMilliseconds(250);
        DateTimeOffset second = baseline.AddMilliseconds(500);

        // Negative control: these two instants are the SAME string under the whole-second
        // format this SDK used to emit, so the assertions below are measured against a
        // collision that was really there.
        Assert.Equal(
            first.ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ", CultureInfo.InvariantCulture),
            second.ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ", CultureInfo.InvariantCulture));

        await pub.EmitMeasurementsAsync(
            "dev-1", "cred-9", new Dictionary<string, double> { ["temperature"] = 21.5 }, first);
        await pub.EmitMeasurementsAsync(
            "dev-1", "cred-9", new Dictionary<string, double> { ["temperature"] = 22.5 }, second);

        Assert.Equal(2, handler.Calls.Count);
        string date = baseline.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture);
        Assert.Contains($"\"occurredTime\":\"{date}T12:00:00.2500000Z\"", handler.Calls[0].Body);
        Assert.Contains($"\"occurredTime\":\"{date}T12:00:00.5000000Z\"", handler.Calls[1].Body);
    }

    [Fact]
    public async Task Throws_when_the_ingress_rejects_the_event()
    {
        var handler = new StubHandler((_, _) => (HttpStatusCode.TooManyRequests, "rate limited"));
        DeviceEventPublisher pub = Publisher(handler);

        GraphQlRequestException ex = await Assert.ThrowsAsync<GraphQlRequestException>(() =>
            pub.EmitMeasurementsAsync("dev-1", "cred-9", new Dictionary<string, double> { ["t"] = 1 }));
        Assert.Equal(429, ex.Status);
    }
}
