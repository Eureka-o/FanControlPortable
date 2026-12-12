using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.Runtime.InteropServices;

namespace FanControl.TempBridge
{
    internal sealed class GpuProbeTiming
    {
        private readonly List<StageTime> stages = new List<StageTime>(6);
        private readonly TimeSample start = TimeSample.Read();
        private TimeSample stageStart;
        private string stageName;

        internal void BeginStage(string name)
        {
            var now = TimeSample.Read();
            RecordStage(now);
            stageName = name;
            stageStart = now;
        }

        internal string Finish(long slowThresholdMs)
        {
            var end = TimeSample.Read();
            var total = new StageTime("total", start, end);
            if (total.WallMs < slowThresholdMs)
                return null;

            RecordStage(end);
            return total + "; " + string.Join("; ", stages);
        }

        private void RecordStage(TimeSample end)
        {
            if (stageName != null)
                stages.Add(new StageTime(stageName, stageStart, end));
        }

        private readonly struct TimeSample
        {
            internal readonly long WallTicks;
            internal readonly long? ThreadCpuTicks;

            private TimeSample(long wallTicks, long? threadCpuTicks)
            {
                WallTicks = wallTicks;
                ThreadCpuTicks = threadCpuTicks;
            }

            internal static TimeSample Read()
            {
                long now = Stopwatch.GetTimestamp();
                // A synchronous probe stays on its worker thread, even while it waits on a native provider.
                long? cpuTicks = GetThreadTimes(GetCurrentThread(), out _, out _, out long kernel, out long user)
                    ? kernel + user
                    : (long?)null;
                return new TimeSample(now, cpuTicks);
            }
        }

        private readonly struct StageTime
        {
            private readonly string name;
            private readonly double? threadCpuMs;
            internal readonly double WallMs;

            internal StageTime(string name, TimeSample start, TimeSample end)
            {
                this.name = name;
                WallMs = (end.WallTicks - start.WallTicks) * (1000.0 / Stopwatch.Frequency);
                threadCpuMs = (end.ThreadCpuTicks - start.ThreadCpuTicks) / (double)TimeSpan.TicksPerMillisecond;
            }

            public override string ToString()
            {
                string cpu = threadCpuMs.HasValue
                    ? threadCpuMs.Value.ToString("0.0", CultureInfo.InvariantCulture) + "ms"
                    : "n/a";
                return string.Format(CultureInfo.InvariantCulture, "{0} wall={1:0.0}ms threadCpu={2}", name, WallMs, cpu);
            }
        }

        [DllImport("kernel32.dll")]
        private static extern IntPtr GetCurrentThread();

        [DllImport("kernel32.dll")]
        private static extern bool GetThreadTimes(IntPtr thread, out long creation, out long exit, out long kernel, out long user);
    }
}
