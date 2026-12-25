// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A zone's reported warmth, laid on its floor and fading out by head height, so the room and the people in it stay readable. The mesh is the zone's own
// volume (its pivot is at floor level); the two properties are the ones CampusView has always set per zone.
Shader "Towerpulse/Zone Glow"
{
    Properties
    {
        baseColorFactor ("Tint", Color) = (0.6, 0.75, 0.95, 0.14)
        emissiveFactor ("Glow", Color) = (0, 0, 0, 1)
        _Rise ("Fades out by, m", Float) = 2.1
        _Floor ("Strength on the floor", Range(0, 2)) = 1.0
        _Wall ("Strength at the foot of a side", Range(0, 2)) = 0.55
    }
    SubShader
    {
        Tags { "RenderPipeline" = "UniversalPipeline" "RenderType" = "Transparent" "Queue" = "Transparent" "IgnoreProjector" = "True" }
        Pass
        {
            Tags { "LightMode" = "UniversalForward" }
            Blend SrcAlpha OneMinusSrcAlpha
            ZWrite Off
            Cull Off
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex Vert
            #pragma fragment Frag
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
            CBUFFER_START(UnityPerMaterial)
                float4 baseColorFactor, emissiveFactor;
                half _Rise, _Floor, _Wall;
            CBUFFER_END
            struct V { float4 cs : SV_POSITION; float2 y : TEXCOORD0; };
            V Vert(float4 positionOS : POSITION, float3 normalOS : NORMAL)
            {
                V o;
                o.cs = TransformObjectToHClip(positionOS.xyz);
                o.y = float2(positionOS.y, abs(normalOS.y));
                return o;
            }
            half4 Frag(V i) : SV_Target
            {
                half up = saturate(1 - i.y.x / _Rise);
                half strength = i.y.y > 0.5 ? (i.y.x < 0.5 ? _Floor : 0) : _Wall * up * up;
                return half4(baseColorFactor.rgb + 0.18 * emissiveFactor.rgb, saturate(baseColorFactor.a * strength));
            }
            ENDHLSL
        }
    }
}
