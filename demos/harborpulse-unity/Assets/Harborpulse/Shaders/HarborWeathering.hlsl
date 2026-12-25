// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What age and weather do to the harbour's surfaces, shared by the scenery and the facades: soft stains, cracks, repairs and rain. There
// are no textures: everything is a function of the world position, and each fine pattern fades out before it is smaller than a pixel.
#ifndef HARBOR_WEATHERING_INCLUDED
#define HARBOR_WEATHERING_INCLUDED

#include "Assets/Harborpulse/Shaders/HarborHaze.hlsl"
float4 _HarborCloudLit;
float4 _HarborCloudShade;
float4 _HarborSkyHaze;

// 0 dry .. 1 streaming wet
float HarborWet() { return saturate(_HarborCloud.z * 2.0); }

// 1 while a pattern of this size (metres) is several pixels wide, 0 once it is about one
float HarborFade(float size, float pixel) { return saturate(1.6 - pixel * 3.2 / size); }

// thin wandering cracks, only in some places
float HarborCrack(float2 p, float pixel)
{
    float ridge = abs(HarborHazeNoise(p * 0.55 + HarborHazeNoise(p * 2.1) * 0.35) - 0.5);
    // broken into short runs, or the ridge closes on itself and reads as a contour line on a map
    float place = smoothstep(0.55, 0.72, HarborHazeNoise(p * 0.11 + 41.0)) * smoothstep(0.42, 0.62, HarborHazeNoise(p * 0.62 + 7.0));
    return (1.0 - smoothstep(0.004, 0.012 + pixel * 0.5, ridge)) * place * HarborFade(0.12, pixel);
}

// where rain stands on level ground
float HarborPuddle(float2 p)
{
    return smoothstep(0.50, 0.64, HarborHazeNoise(p * 0.21) * 0.66 + HarborHazeNoise(p * 0.83 + 17.0) * 0.34);
}

// the overcast sky a wet surface mirrors, along a reflected ray
float3 HarborWetSky(float3 r)
{
    return lerp(_HarborSkyHaze.rgb, lerp(_HarborCloudShade.rgb, _HarborCloudLit.rgb, 0.45), saturate(r.y * 2.2));
}
#endif
