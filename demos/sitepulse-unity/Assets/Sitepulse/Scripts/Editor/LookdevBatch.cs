// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using UnityEditor;

namespace DeviceChain.Sitepulse.EditorTools
{
    /// <summary>
    /// One <c>-executeMethod</c> for a look change: rebuild the generated scene and its props from the committed art, then the IL2CPP
    /// player, so a render shows exactly what the art source and the builder now say.
    /// </summary>
    public static class LookdevBatch
    {
        public static void RebuildAndBuildPlayer()
        {
            try
            {
                QuarryBuilder.BuildAll();
                BuildPlayer.Windows64Il2Cpp();
            }
            catch (Exception e)
            {
                UnityEngine.Debug.LogError("[sitepulse] lookdev batch FAILED: " + e);
                EditorApplication.Exit(1);
            }
        }
    }
}
