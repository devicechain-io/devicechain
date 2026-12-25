// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The walls and roofs: a flat painted colour as before, with the material's own pattern drawn from the world position (brick bond,
// clapboard, roof slates, ribbed steel, or plain render and stone), dirt at the foot, streaks under the eaves, and rain. Lit and fogged
// as URP's Lit shader does it, so a facade stands beside the Lit steel and glass without a step in tone.
Shader "Harborpulse/Facade"
{
    Properties
    {
        _BaseColor("Colour", Color) = (1,1,1,1)
        _Pattern("0 plain, 1 brick, 2 clapboard, 3 slates, 4 ribbed", Float) = 0
    }
    SubShader
    {
        Tags { "RenderPipeline"="UniversalPipeline" "RenderType"="Opaque" "Queue"="Geometry" }
        HLSLINCLUDE
        #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
        CBUFFER_START(UnityPerMaterial)
        float4 _BaseColor;
        float _Pattern;
        CBUFFER_END
        ENDHLSL
        Pass
        {
            Name "Facade"
            Tags { "LightMode"="UniversalForward" }
            HLSLPROGRAM
            #pragma vertex Vert
            #pragma fragment Frag
            #pragma multi_compile_instancing
            #pragma multi_compile _ _MAIN_LIGHT_SHADOWS _MAIN_LIGHT_SHADOWS_CASCADE
            #pragma multi_compile_fragment _ _SHADOWS_SOFT _SHADOWS_SOFT_LOW _SHADOWS_SOFT_MEDIUM _SHADOWS_SOFT_HIGH
            #pragma multi_compile _ _ADDITIONAL_LIGHTS
            #pragma multi_compile _ _CLUSTER_LIGHT_LOOP
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Lighting.hlsl"
            #include "Assets/Harborpulse/Shaders/HarborWeathering.hlsl"
            struct Attributes { float4 positionOS : POSITION; float3 normalOS : NORMAL; UNITY_VERTEX_INPUT_INSTANCE_ID };
            struct Varyings { float4 positionCS : SV_POSITION; float3 world : TEXCOORD0; half3 normalWS : TEXCOORD1; };
            Varyings Vert(Attributes i)
            {
                UNITY_SETUP_INSTANCE_ID(i);
                Varyings o;
                o.world = TransformObjectToWorld(i.positionOS.xyz);
                o.positionCS = TransformWorldToHClip(o.world);
                o.normalWS = TransformObjectToWorldNormal(i.normalOS);
                return o;
            }

            // u runs along the wall (or along the eaves), v up it (or up the slope), in metres
            float Pattern(float u, float v, float2 px, inout float3 n, float3 along)
            {
                float2 cell; float2 f; float tone = 1;
                if (_Pattern < 0.5) return 1;
                if (_Pattern < 1.5)
                {
                    const float2 size = float2(0.34, 0.11);
                    v /= size.y; u = u / size.x + fmod(abs(floor(v)), 2) * 0.5;
                    cell = floor(float2(u, v)); f = frac(float2(u, v));
                    float fade = HarborFade(size.y, px.y);
                    float2 edge = min(f, 1 - f) * size;
                    float mortar = 1 - smoothstep(0.004, 0.012, min(edge.x, edge.y));
                    float h = HarborHazeHash(cell);
                    tone = lerp(1, lerp(0.86 + 0.26 * h, 1.22, mortar * 0.75), fade);
                    // a few burnt headers
                    tone *= 1 - step(0.94, h) * 0.22 * fade;
                }
                else if (_Pattern < 2.5)
                {
                    const float row = 0.15;
                    float at = v / row; float course = floor(at); float rise = frac(at);
                    float fade = HarborFade(row, px.y);
                    float board = HarborHazeHash(float2(floor(u / 2.4 + HarborHazeHash(float2(course, 3)) * 7), course));
                    // each board laps over the one below: a hard shadow under its butt, then the board leaning out
                    float lap = smoothstep(0.80, 0.97, rise);
                    tone = lerp(1, (0.95 + 0.09 * board) * (1 - lap * 0.30), fade);
                }
                else if (_Pattern < 3.5)
                {
                    const float2 size = float2(0.38, 0.26);
                    v /= size.y; u = u / size.x + HarborHazeHash(float2(floor(v), 9)) * 0.7 + fmod(abs(floor(v)), 2) * 0.5;
                    cell = floor(float2(u, v)); f = frac(float2(u, v));
                    float fade = HarborFade(size.y, px.y);
                    float h = HarborHazeHash(cell);
                    float butt = 1 - smoothstep(0.0, 0.16, f.y);
                    float side = 1 - smoothstep(0.02, 0.06, min(f.x, 1 - f.x));
                    tone = lerp(1, (0.84 + 0.32 * h) * (1 - 0.34 * max(butt, side * 0.7)), fade);
                }
                else
                {
                    float rib = u / 0.24; float fade = HarborFade(0.24, px.x);
                    n = normalize(n + along * sin(rib * 6.2832) * 0.55 * fade);
                    tone = lerp(1, 0.96 + 0.05 * HarborHazeHash(float2(floor(rib / 4), 5)), fade);
                }
                return tone;
            }

            half4 Frag(Varyings i) : SV_Target
            {
                float3 n = normalize(i.normalWS);
                float3 p = i.world;
                float level = abs(n.y);
                float3 along = level < 0.98 ? normalize(float3(-n.z, 0, n.x)) : float3(1, 0, 0);
                float3 up = cross(n, along); up *= up.y < 0 ? -1 : 1;
                float u = dot(p, along);
                float v = dot(p, up);
                float2 px = float2(fwidth(u), fwidth(v));
                float3 albedo = _BaseColor.rgb;
                float tone = level < 0.98 ? Pattern(u, v, px, n, along) : 1;
                // broad fading and dirt; long vertical streaks on a wall
                tone *= 0.93 + 0.14 * HarborHazeNoise(float2(u, v) * 0.45 + 3.0);
                if (level < 0.4)
                {
                    float streak = HarborHazeNoise(float2(u * 2.3, v * 0.16));
                    tone *= 1 - 0.13 * smoothstep(0.52, 0.86, streak) * HarborFade(0.4, px.x);
                    // the quays stand level at 2.4 m: splashed dirt climbs the first metre of every wall on them
                    if (abs(p.x) < 240 && p.z < 140 && p.y > 2.2)
                        tone *= 1 - 0.30 * (1 - smoothstep(0.0, 0.55 + 0.7 * HarborHazeNoise(float2(u * 0.9, 1.7)), p.y - 2.4));
                }
                float wet = HarborWet();
                // the level tops of quay stone and the breakwaters: cast bays with open joints, cracked and holding water
                float bays = _Pattern < 0.5 && n.y > 0.98 ? 1 : 0;
                [branch] if (bays > 0)
                {
                    float pixel = max(px.x, max(fwidth(p.x), fwidth(p.z)));
                    float2 bay = p.xz / 4.0; float2 off = (0.5 - abs(frac(bay) - 0.5)) * 4.0;
                    float open = 1 - smoothstep(0.02, 0.05 + pixel, min(off.x, off.y));
                    tone *= 0.92 + 0.14 * HarborHazeHash(floor(bay)) + 0.12 * (HarborHazeNoise(p.xz * 1.6) - 0.5);
                    tone *= (1 - 0.32 * open * HarborFade(0.25, pixel)) * (1 - 0.18 * HarborCrack(p.xz, pixel)) * (1 - 0.30 * wet * HarborPuddle(p.xz));
                }
                albedo *= tone * (1 - 0.20 * wet);

                InputData inputData = (InputData)0;
                inputData.positionWS = p;
                inputData.normalizedScreenSpaceUV = GetNormalizedScreenSpaceUV(i.positionCS);
                Light mainLight = GetMainLight(TransformWorldToShadowCoord(p), p, half4(1, 1, 1, 1));
                float3 light = SampleSH(n) + mainLight.color * (saturate(dot(n, mainLight.direction)) * mainLight.shadowAttenuation);
                #if defined(_ADDITIONAL_LIGHTS)
                uint lightCount = GetAdditionalLightsCount();
                #if USE_CLUSTER_LIGHT_LOOP
                [loop] for (uint lightIndex = 0; lightIndex < min(URP_FP_DIRECTIONAL_LIGHTS_COUNT, MAX_VISIBLE_LIGHTS); lightIndex++)
                {
                    CLUSTER_LIGHT_LOOP_SUBTRACTIVE_LIGHT_CHECK
                    Light l = GetAdditionalLight(lightIndex, p);
                    light += l.color * (l.distanceAttenuation * saturate(dot(n, l.direction)));
                }
                #endif
                LIGHT_LOOP_BEGIN(lightCount)
                    Light l = GetAdditionalLight(lightIndex, p);
                    light += l.color * (l.distanceAttenuation * saturate(dot(n, l.direction)));
                LIGHT_LOOP_END
                #endif
                float3 c = albedo * 0.96 * light;
                // a wet roof mirrors the sky at a grazing look
                [branch] if (wet > 0.01 && n.y > 0.3)
                {
                    float3 view = normalize(_WorldSpaceCameraPos - p);
                    c += HarborWetSky(reflect(-view, n)) * pow(1 - saturate(dot(n, view)), 5) * wet * 0.4;
                }
                // the engine's squared exponential fog, as the Lit materials have it
                float z = dot(p - _WorldSpaceCameraPos, -UNITY_MATRIX_V[2].xyz) * unity_FogParams.x;
                return half4(lerp(unity_FogColor.rgb, c, exp2(-z * z)), 1);
            }
            ENDHLSL
        }
        Pass
        {
            Name "ShadowCaster"
            Tags { "LightMode"="ShadowCaster" }
            ZWrite On
            ColorMask 0
            HLSLPROGRAM
            #pragma vertex ShadowVert
            #pragma fragment ShadowFrag
            #pragma multi_compile_instancing
            #include "Assets/Harborpulse/Shaders/HarborShadowCaster.hlsl"
            ENDHLSL
        }
        Pass
        {
            Name "DepthOnly"
            Tags { "LightMode"="DepthOnly" }
            ZWrite On
            ColorMask R
            HLSLPROGRAM
            #pragma vertex DepthVert
            #pragma fragment DepthFrag
            #pragma multi_compile_instancing
            struct Attributes { float4 positionOS : POSITION; UNITY_VERTEX_INPUT_INSTANCE_ID };
            float4 DepthVert(Attributes i) : SV_POSITION { UNITY_SETUP_INSTANCE_ID(i); return TransformObjectToHClip(i.positionOS.xyz); }
            half DepthFrag() : SV_Target { return 0; }
            ENDHLSL
        }
    }
}
