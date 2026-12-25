// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The meeting room's reported warmth, painted on the inside of its volume: floor, far walls and ceiling, never a surface between the camera and the people
// (front faces are culled). Within _Reach metres of a ceiling outlet the colour turns neutral-cool. CampusView sets the warm colour, RoomAir the rest.
Shader "Towerpulse/Room Air"
{
    Properties
    {
        baseColorFactor ("Tint", Color) = (0.6, 0.75, 0.95, 0.14)
        emissiveFactor ("Glow", Color) = (0, 0, 0, 1)
    }
    SubShader
    {
        Tags { "RenderPipeline" = "UniversalPipeline" "RenderType" = "Transparent" "Queue" = "Transparent" "IgnoreProjector" = "True" }
        Pass
        {
            Tags { "LightMode" = "UniversalForward" }
            Blend SrcAlpha OneMinusSrcAlpha
            ZWrite Off
            Cull Front
            HLSLPROGRAM
            #pragma target 3.5
            #pragma vertex Vert
            #pragma fragment Frag
            #include "Packages/com.unity.render-pipelines.universal/ShaderLibrary/Core.hlsl"
            CBUFFER_START(UnityPerMaterial)
                float4 baseColorFactor, emissiveFactor;
            CBUFFER_END
            float4 _Cool, _Outlet0, _Outlet1, _Outlet2, _Outlet3;
            float _Reach;
            struct V { float4 cs : SV_POSITION; float3 ws : TEXCOORD0; float2 y : TEXCOORD1; };
            V Vert(float4 positionOS : POSITION, float3 normalOS : NORMAL)
            {
                V o;
                o.ws = TransformObjectToWorld(positionOS.xyz);
                if (normalOS.y > 0.5) o.ws.y -= 0.04;                  // the top lies on the slab above: keep it just under
                o.cs = TransformWorldToHClip(o.ws);
                o.y = float2(positionOS.y, normalOS.y);
                return o;
            }
            half4 Frag(V i) : SV_Target
            {
                half strength;
                if (i.y.y < -0.5) strength = 1.0;                                   // floor
                else if (i.y.y > 0.5) strength = 0.55;                              // ceiling
                else strength = lerp(0.55, 0.22, saturate(i.y.x / 3.4));            // far walls
                float3 squash = float3(1, 0.6, 1);
                float d = min(min(length((i.ws - _Outlet0.xyz) * squash), length((i.ws - _Outlet1.xyz) * squash)),
                              min(length((i.ws - _Outlet2.xyz) * squash), length((i.ws - _Outlet3.xyz) * squash)));
                half turned = smoothstep(0, 1, saturate((_Reach - d) / 1.6));
                half4 warm = half4(baseColorFactor.rgb + 0.18 * emissiveFactor.rgb, baseColorFactor.a);
                half4 c = lerp(warm, _Cool, turned);
                return half4(c.rgb, saturate(c.a * strength));
            }
            ENDHLSL
        }
    }
}
