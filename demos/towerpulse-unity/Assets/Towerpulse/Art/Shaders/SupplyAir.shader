// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One soft streak of supply air: the particle's own colour, fading to nothing at the edges of its quad.
Shader "Towerpulse/Supply Air"
{
    SubShader
    {
        Tags { "RenderPipeline" = "UniversalPipeline" "RenderType" = "Transparent" "Queue" = "Transparent+10" "IgnoreProjector" = "True" }
        Pass
        {
            Tags { "LightMode" = "UniversalForward" }
            Blend SrcAlpha OneMinusSrcAlpha
            ZWrite Off
            Cull Off
            HLSLPROGRAM
            #pragma vertex Vert
            #pragma fragment Frag
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
            struct V { float4 cs : SV_POSITION; half4 c : COLOR; float2 uv : TEXCOORD0; };
            V Vert(float4 p : POSITION, half4 c : COLOR, float2 uv : TEXCOORD0)
            {
                V o;
                o.cs = TransformObjectToHClip(p.xyz);
                o.c = c;
                o.uv = uv * 2 - 1;
                return o;
            }
            half4 Frag(V i) : SV_Target
            {
                half2 e = saturate(1 - i.uv * i.uv);
                return half4(i.c.rgb, i.c.a * e.x * e.y);
            }
            ENDHLSL
        }
    }
}
