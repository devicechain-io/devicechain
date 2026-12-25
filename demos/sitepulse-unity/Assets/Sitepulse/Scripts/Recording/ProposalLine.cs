// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

using System;
using System.Text.Json;
using DeviceChain.Demos.Platform;
using DeviceChain.Demos.Platform.Recording;

namespace DeviceChain.Sitepulse.Recording
{
    /// <summary>
    /// One state of a command proposal as the platform recorded it (proposals.ndjson, optional): a command an agent asked for and
    /// the people who decided it. The take's approval driver writes a line whenever the platform's proposal changes state, read back
    /// from the platform's own <c>agentProposal</c> record, never from what the driver did: <see cref="RecordLine.T"/> and
    /// <see cref="RecordLine.Utc"/> are when the driver saw the change, on the recording's clock (the offset to the run's start is
    /// read from observed.ndjson), and <see cref="At"/> is the platform's own time for it (created, or the approval that decided it).
    /// </summary>
    public sealed class ProposalLine : RecordLine
    {
        public const string Kind = "proposal";
        public const string FileName = "proposals.ndjson";

        /// <summary>The platform token of the device the proposed command is addressed to.</summary>
        public string Device { get; set; }

        /// <summary>The proposed command's name.</summary>
        public string Name { get; set; }

        /// <summary>The proposal's state as the platform names it: PROPOSED, EXECUTED, REJECTED, EXPIRED, REFUSED, CANCELLED or KILLED.</summary>
        public string State { get; set; }

        /// <summary>The proposal's token.</summary>
        public string Token { get; set; }

        /// <summary>How many distinct people approved it so far.</summary>
        public int Approvals { get; set; }

        /// <summary>The platform's time for this state.</summary>
        public DateTimeOffset? At { get; set; }

        /// <summary>The token of the command the approval queued, once there is one.</summary>
        public string Command { get; set; }

        protected override void WriteFields(Utf8JsonWriter w)
        {
            w.WriteString("dev", Device);
            w.WriteString("n", Name);
            w.WriteString("state", State);
            w.WriteString("token", Token);
            w.WriteNumber("approvals", Approvals);
            JsonIo.WriteTime(w, "at", At);
            JsonIo.WriteStr(w, "command", Command);
        }

        public static ProposalLine Read(JsonElement e)
        {
            var l = new ProposalLine();
            l.ReadCommon(e);
            if (l.K != Kind) throw new RecordingFormatException($"a {FileName} line is not a proposal: {l.K}");
            l.Device = JsonIo.RequireStr(e, "dev", "proposal");
            l.Name = JsonIo.RequireStr(e, "n", "proposal");
            l.State = JsonIo.RequireStr(e, "state", "proposal");
            l.Token = JsonIo.RequireStr(e, "token", "proposal");
            l.Approvals = (int)JsonIo.Long(e, "approvals");
            var at = JsonIo.Str(e, "at");
            l.At = at != null ? JsonIo.ParseTime(at, "proposal.at") : (DateTimeOffset?)null;
            l.Command = JsonIo.Str(e, "command");
            return l;
        }
    }
}
