// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The campus's lit surface: concrete, brick, paving, timber, lawn. The models carry no texture coordinates worth the name, so the pattern is laid on in metres
// along whichever axis the face looks down (world space for what never moves, object space for props), and the relief comes from the same map. One map holds
// two things: R how far between the two colours, G the height.
Shader "Towerpulse/Campus Surface"
{
    Properties
    {
        _ColorA ("Colour at 1", Color) = (0.6, 0.6, 0.6, 1)
        _ColorB ("Colour at 0", Color) = (0.4, 0.4, 0.4, 1)
        [NoScaleOffset] _Map ("R tone, G height", 2D) = "white" {}
        _Size ("Pattern size, m", Float) = 1
        _Bump ("Relief", Float) = 1
        _Smooth ("Smoothness", Range(0, 1)) = 0.2
        _SmoothVar ("Smoothness from tone", Range(-1, 1)) = 0
        _Metallic ("Metallic", Range(0, 1)) = 0
        _Macro ("Large-scale variation", Range(0, 1)) = 0
        _MacroSize ("Large-scale size, m", Float) = 40
        [Toggle] _ObjectSpace ("Pattern fixed to the object", Float) = 0
        [Toggle(_MATTE)] _Matte ("Outdoor matte: sun, sky and haze only", Float) = 0
    }
    SubShader
    {
        Tags { "RenderPipeline" = "UniversalPipeline" "RenderType" = "Opaque" "Queue" = "Geometry" }

        HLSLINCLUDE
        #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
        CBUFFER_START(UnityPerMaterial)
            half4 _ColorA, _ColorB;
            float4 _Map_TexelSize;
            float _Size, _MacroSize;
            half _Bump, _Smooth, _SmoothVar, _Metallic, _Macro, _ObjectSpace, _Matte;
        CBUFFER_END
        TEXTURE2D(_Map); SAMPLER(sampler_Map);
        ENDHLSL

        Pass
        {
            Name "ForwardLit"
            Tags { "LightMode" = "UniversalForward" }
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex Vert
            #pragma fragment Frag
            #pragma shader_feature_local_fragment _MATTE
            #pragma multi_compile _ _MAIN_LIGHT_SHADOWS _MAIN_LIGHT_SHADOWS_CASCADE
            #pragma multi_compile _ _ADDITIONAL_LIGHTS
            #pragma multi_compile_fragment _ _REFLECTION_PROBE_BLENDING
            #pragma multi_compile_fragment _ _REFLECTION_PROBE_BOX_PROJECTION
            #pragma multi_compile_fragment _ _REFLECTION_PROBE_ATLAS
            #pragma multi_compile_fragment _ _SHADOWS_SOFT _SHADOWS_SOFT_LOW _SHADOWS_SOFT_MEDIUM _SHADOWS_SOFT_HIGH
            #pragma multi_compile_fragment _ _SCREEN_SPACE_OCCLUSION
            #pragma multi_compile _ _CLUSTER_LIGHT_LOOP
            #include_with_pragmas "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Fog.hlsl"
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Lighting.hlsl"

            struct Attributes { float4 positionOS : POSITION; float3 normalOS : NORMAL; };
            struct Varyings
            {
                float4 positionCS : SV_POSITION;
                float3 positionWS : TEXCOORD0;
                float3 normalWS : TEXCOORD1;
                float3 patternPos : TEXCOORD2;
                float3 patternNormal : TEXCOORD3;
                half3 sh : TEXCOORD4;
            };

            Varyings Vert(Attributes v)
            {
                Varyings o;
                o.positionWS = TransformObjectToWorld(v.positionOS.xyz);
                o.positionCS = TransformWorldToHClip(o.positionWS);
                o.normalWS = TransformObjectToWorldNormal(v.normalOS);
                o.patternPos = _ObjectSpace > 0.5 ? v.positionOS.xyz : o.positionWS;
                o.patternNormal = _ObjectSpace > 0.5 ? v.normalOS : o.normalWS;
                o.sh = SampleSH(o.normalWS);
                return o;
            }

            half4 Frag(Varyings i) : SV_Target
            {
                float3 n = normalize(i.patternNormal), a = abs(n), p = i.patternPos;
                float2 uv; float3 uDir, vDir;
                if (a.y >= a.x && a.y >= a.z) { uv = p.xz; uDir = float3(1, 0, 0); vDir = float3(0, 0, 1); }
                else if (a.x >= a.z) { uv = p.zy; uDir = float3(0, 0, 1); vDir = float3(0, 1, 0); }
                else { uv = p.xy; uDir = float3(1, 0, 0); vDir = float3(0, 1, 0); }

                float2 st = uv / _Size;
                float e = _Map_TexelSize.x;
                half2 m = SAMPLE_TEXTURE2D(_Map, sampler_Map, st).rg;
                float2 dx = ddx(st), dy = ddy(st);
                float3 bent = n;
                float relief = _Bump * (1 - saturate(max(dot(dx, dx), dot(dy, dy)) / (16 * e * e)));       // gone by four texels a pixel, where it has averaged out
                [branch] if (relief > 0)
                {
                    half hu = SAMPLE_TEXTURE2D_GRAD(_Map, sampler_Map, st + float2(e, 0), dx, dy).g;
                    half hv = SAMPLE_TEXTURE2D_GRAD(_Map, sampler_Map, st + float2(0, e), dx, dy).g;
                    bent = n - relief * ((hu - m.g) * uDir + (hv - m.g) * vDir);
                }
                float3 normalWS = _ObjectSpace > 0.5 ? TransformObjectToWorldNormal(bent) : normalize(bent);

                half tone = m.r;
                float2 far = uv / _MacroSize + 0.37, fx = ddx(far), fy = ddy(far);
                half macro = 0;
                [branch] if (_Macro > 0) macro = SAMPLE_TEXTURE2D_GRAD(_Map, sampler_Map, far, fx, fy).r - 0.5;
                half3 albedo = lerp(_ColorB.rgb, _ColorA.rgb, tone) * (1 + 2 * _Macro * macro);

            #if defined(_MATTE)
                // lawn, asphalt, gravel, a neighbour's wall: they fill half the frame and neither shine nor stand near a lamp
                Light sun = GetMainLight(TransformWorldToShadowCoord(i.positionWS));
                half ao = lerp(1, 0.55 + 0.45 * m.g, saturate(_Bump));
                half3 sky = SampleSHPixel(i.sh, normalWS) * ao;
                half3 day = sun.color * (sun.shadowAttenuation * saturate(dot(normalWS, sun.direction)));
              #if defined(_SCREEN_SPACE_OCCLUSION)
                AmbientOcclusionFactor crease = GetScreenSpaceAmbientOcclusion(GetNormalizedScreenSpaceUV(i.positionCS));
                sky *= crease.indirectAmbientOcclusion;
                day *= crease.directAmbientOcclusion;
              #endif
                return half4(MixFog(saturate(albedo) * (sky + day), InitializeInputDataFog(float4(i.positionWS, 1), 0)), 1);
            #else
                InputData input = (InputData)0;
                input.positionWS = i.positionWS;
                input.positionCS = i.positionCS;
                input.normalWS = normalWS;
                input.viewDirectionWS = GetWorldSpaceNormalizeViewDir(i.positionWS);
                input.shadowCoord = TransformWorldToShadowCoord(i.positionWS);
                input.fogCoord = InitializeInputDataFog(float4(i.positionWS, 1), 0);
                input.normalizedScreenSpaceUV = GetNormalizedScreenSpaceUV(i.positionCS);
                input.bakedGI = SampleSHPixel(i.sh, normalWS);
                input.shadowMask = half4(1, 1, 1, 1);

                SurfaceData s = (SurfaceData)0;
                s.albedo = saturate(albedo);
                s.metallic = _Metallic;
                s.smoothness = saturate(_Smooth + _SmoothVar * (tone - 0.5));
                s.occlusion = lerp(1, 0.55 + 0.45 * m.g, saturate(_Bump));
                s.normalTS = half3(0, 0, 1);
                s.alpha = 1;
                half4 c = UniversalFragmentPBR(input, s);
                c.rgb = MixFog(c.rgb, input.fogCoord);
                return half4(c.rgb, 1);
            #endif
            }
            ENDHLSL
        }

        Pass
        {
            Name "ShadowCaster"
            Tags { "LightMode" = "ShadowCaster" }
            ColorMask 0
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex Vert
            #pragma fragment Frag
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Shadows.hlsl"
            float3 _LightDirection;
            float4 Vert(float4 positionOS : POSITION, float3 normalOS : NORMAL) : SV_POSITION
            {
                float3 ws = TransformObjectToWorld(positionOS.xyz);
                float4 cs = TransformWorldToHClip(ApplyShadowBias(ws, TransformObjectToWorldNormal(normalOS), _LightDirection));
                return ApplyShadowClamping(cs);
            }
            half4 Frag() : SV_Target { return 0; }
            ENDHLSL
        }

        Pass
        {
            Name "DepthOnly"
            Tags { "LightMode" = "DepthOnly" }
            ColorMask R
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex Vert
            #pragma fragment Frag
            float4 Vert(float4 positionOS : POSITION) : SV_POSITION { return TransformObjectToHClip(positionOS.xyz); }
            half Frag(float4 cs : SV_POSITION) : SV_Target { return cs.z; }
            ENDHLSL
        }

        Pass
        {
            Name "DepthNormals"
            Tags { "LightMode" = "DepthNormals" }
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex Vert
            #pragma fragment Frag
            struct V { float4 cs : SV_POSITION; float3 n : TEXCOORD0; };
            V Vert(float4 positionOS : POSITION, float3 normalOS : NORMAL)
            {
                V o;
                o.cs = TransformObjectToHClip(positionOS.xyz);
                o.n = TransformObjectToWorldNormal(normalOS);
                return o;
            }
            half4 Frag(V i) : SV_Target { return half4(NormalizeNormalPerPixel(i.n), 0); }
            ENDHLSL
        }
    }
}
