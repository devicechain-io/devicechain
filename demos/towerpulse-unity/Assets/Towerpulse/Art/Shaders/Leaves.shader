// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Foliage: flat cards of leaves cut out by their alpha. Many cards lie over one another, so a leaf gets only what can be seen on it: the sun with its
// shadow, wrapped round the crown (the cards' normals point out from it), some light coming through against the sun, the sky, and the haze.
Shader "Towerpulse/Leaves"
{
    Properties
    {
        [NoScaleOffset] _BaseMap ("Leaves", 2D) = "white" {}
        _Cutoff ("Alpha cut", Range(0, 1)) = 0.45
        _Tint ("Tint", Color) = (1, 1, 1, 1)
        _Through ("Light through", Range(0, 1)) = 0.35
    }
    SubShader
    {
        Tags { "RenderPipeline" = "UniversalPipeline" "RenderType" = "TransparentCutout" "Queue" = "AlphaTest" }
        Cull Off

        HLSLINCLUDE
        #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
        CBUFFER_START(UnityPerMaterial)
            half4 _Tint;
            half _Cutoff, _Through;
        CBUFFER_END
        TEXTURE2D(_BaseMap); SAMPLER(sampler_BaseMap);
        struct Attributes { float4 positionOS : POSITION; float3 normalOS : NORMAL; float2 uv : TEXCOORD0; };
        struct Cut { float4 positionCS : SV_POSITION; float2 uv : TEXCOORD0; half3 normalWS : TEXCOORD1; };
        void Trim(float2 uv) { clip(SAMPLE_TEXTURE2D(_BaseMap, sampler_BaseMap, uv).a - _Cutoff); }
        Cut CutVert(Attributes v)
        {
            Cut o;
            o.positionCS = TransformObjectToHClip(v.positionOS.xyz);
            o.uv = v.uv;
            o.normalWS = (half3)TransformObjectToWorldNormal(v.normalOS);
            return o;
        }
        ENDHLSL

        Pass
        {
            Name "ForwardLit"
            Tags { "LightMode" = "UniversalForward" }
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex Vert
            #pragma fragment Frag
            #pragma multi_compile _ _MAIN_LIGHT_SHADOWS _MAIN_LIGHT_SHADOWS_CASCADE
            #include_with_pragmas "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Fog.hlsl"
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Lighting.hlsl"
            struct Varyings
            {
                float4 positionCS : SV_POSITION;
                float3 positionWS : TEXCOORD0;
                float2 uv : TEXCOORD1;
                half3 sky : TEXCOORD2;
                half2 sun : TEXCOORD3;      // x: on the lit side, y: through the leaf
            };
            Varyings Vert(Attributes v)
            {
                Varyings o;
                o.positionWS = TransformObjectToWorld(v.positionOS.xyz);
                o.positionCS = TransformWorldToHClip(o.positionWS);
                o.uv = v.uv;
                half3 n = (half3)TransformObjectToWorldNormal(v.normalOS), l = (half3)_MainLightPosition.xyz;
                half3 view = (half3)normalize(GetCameraPositionWS() - o.positionWS);
                o.sky = SampleSH(n);
                o.sun = half2(saturate(dot(n, l) * 0.75 + 0.25), _Through * pow(saturate(dot(-view, l)), 3));
                return o;
            }
            half4 Frag(Varyings i) : SV_Target
            {
                half4 leaf = SAMPLE_TEXTURE2D(_BaseMap, sampler_BaseMap, i.uv);
                clip(leaf.a - _Cutoff);
                half shade = MainLightRealtimeShadow(TransformWorldToShadowCoord(i.positionWS));
                half3 light = i.sky + _MainLightColor.rgb * (shade * (i.sun.x + i.sun.y));
                half3 c = leaf.rgb * _Tint.rgb * light;
                return half4(MixFog(c, InitializeInputDataFog(float4(i.positionWS, 1), 0)), 1);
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
            #pragma vertex ShadowVert
            #pragma fragment Frag
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Shadows.hlsl"
            float3 _LightDirection;
            Cut ShadowVert(Attributes v)
            {
                Cut o = CutVert(v);
                o.positionCS = ApplyShadowClamping(TransformWorldToHClip(ApplyShadowBias(TransformObjectToWorld(v.positionOS.xyz), o.normalWS, _LightDirection)));
                return o;
            }
            half4 Frag(Cut i) : SV_Target { Trim(i.uv); return 0; }
            ENDHLSL
        }

        Pass
        {
            Name "DepthOnly"
            Tags { "LightMode" = "DepthOnly" }
            ColorMask R
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex CutVert
            #pragma fragment Frag
            half Frag(Cut i) : SV_Target { Trim(i.uv); return i.positionCS.z; }
            ENDHLSL
        }

        Pass
        {
            Name "DepthNormals"
            Tags { "LightMode" = "DepthNormals" }
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex CutVert
            #pragma fragment Frag
            half4 Frag(Cut i) : SV_Target { Trim(i.uv); return half4(NormalizeNormalPerPixel(i.normalWS), 0); }
            ENDHLSL
        }
    }
}
