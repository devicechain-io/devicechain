// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The shadow pass of the harbour's own opaque shaders: the main light only.
#ifndef HARBOR_SHADOW_CASTER_INCLUDED
#define HARBOR_SHADOW_CASTER_INCLUDED
#include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
#include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Shadows.hlsl"
float3 _LightDirection;
struct ShadowAttributes { float4 positionOS : POSITION; float3 normalOS : NORMAL; UNITY_VERTEX_INPUT_INSTANCE_ID };
float4 ShadowVert(ShadowAttributes i) : SV_POSITION
{
    UNITY_SETUP_INSTANCE_ID(i);
    float3 world = TransformObjectToWorld(i.positionOS.xyz);
    return ApplyShadowClamping(TransformWorldToHClip(ApplyShadowBias(world, TransformObjectToWorldNormal(i.normalOS), _LightDirection)));
}
half4 ShadowFrag() : SV_Target { return 0; }
#endif
