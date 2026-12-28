// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

Shader "Harborpulse/WetWellWater"
{
    Properties { _Streak ("Flow streak mapping", Float) = 0 }
    SubShader
    {
        Tags { "RenderType"="Transparent" "Queue"="Transparent-40" "RenderPipeline"="UniversalPipeline" }
        Pass
        {
            Tags { "LightMode"="UniversalForward" }
            Blend SrcAlpha OneMinusSrcAlpha
            ZWrite Off
            Cull Off
            HLSLPROGRAM
            #pragma vertex Vert
            #pragma fragment Frag
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Lighting.hlsl"
            #include "HarborWaves.hlsl"
            float4 _HarborSkyZenith;
            CBUFFER_START(UnityPerMaterial)
                float _Streak;
            CBUFFER_END
            struct Attributes { float4 positionOS : POSITION; };
            struct Varyings { float4 positionCS : SV_POSITION; float3 positionWS : TEXCOORD0; float3 positionOS : TEXCOORD1; };
            Varyings Vert(Attributes i)
            {
                Varyings o; float3 p = TransformObjectToWorld(i.positionOS.xyz);
                p.y -= _Streak * 0.15 * i.positionOS.z; // the outflow falls into the harbour (object z runs 0 to 1 along it)
                o.positionOS = i.positionOS.xyz;
                p.y += (1 - _Streak) * sin(p.x * 12 + _WaterTime * 1.7) * cos(p.z * 9 - _WaterTime) * 0.007;
                o.positionWS = p; o.positionCS = TransformWorldToHClip(p); return o;
            }
            float StreakHash(float2 p) { p = frac(p * float2(123.34, 456.21)); p += dot(p, p + 45.32); return frac(p.x * p.y); }
            float StreakNoise(float2 p)
            {
                float2 i = floor(p), f = frac(p), u = f * f * (3 - 2 * f);
                return lerp(lerp(StreakHash(i), StreakHash(i + float2(1, 0)), u.x), lerp(StreakHash(i + float2(0, 1)), StreakHash(i + float2(1, 1)), u.x), u.y);
            }
            half4 Frag(Varyings i) : SV_Target
            {
                if (_Streak > 0.5)
                {
                    // the pump's outflow: churned water, lit by the scene like the harbour round it (it never glows), its foam
                    // drawn out along the flow and lost in the sea at its end
                    float around = atan2(i.positionOS.y + 0.18 * i.positionOS.z, i.positionOS.x);
                    float2 q = float2(around * 3.2, i.positionOS.z * 2.5 - _WaterTime * 3.5);
                    float foam = StreakNoise(q) * 0.6 + StreakNoise(q * float2(2.3, 2.7) + 11) * 0.4;
                    foam = smoothstep(0.25, 0.8, foam);
                    float3 lit = _HarborSkyZenith.rgb * 0.8 + dot(GetMainLight().color, float3(0.3, 0.6, 0.1)) * 0.4 + 0.08;
                    return half4(lerp(float3(0.34, 0.46, 0.47), float3(0.74, 0.79, 0.79), foam) * lit, (0.6 + foam * 0.3) * (1 - smoothstep(0.7, 1, i.positionOS.z)));
                }
                float3 n = normalize(float3(cos(i.positionWS.x * 12 + _WaterTime) * 0.035, 1, sin(i.positionWS.z * 9 - _WaterTime) * 0.035));
                Light light = GetMainLight();
                float3 colour = HarborWaterLight(float3(0.07, 0.35, 0.42), n, normalize(GetWorldSpaceViewDir(i.positionWS)), light.direction, light.color, _HarborSkyZenith.rgb + 0.28);
                return half4(colour, 0.63);
            }
            ENDHLSL
        }
    }
    Fallback Off
}
