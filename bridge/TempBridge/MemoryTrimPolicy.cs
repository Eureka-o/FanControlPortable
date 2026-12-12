using System;
using System.Runtime.InteropServices;

namespace FanControl.TempBridge
{
    internal sealed class MemoryTrimPolicy
    {
        private const long StartupDelayMs = 35_000;
        private const long AcTrimIntervalMs = 165_000;
        private const long BatteryTrimIntervalMs = 360_000;
        private const long BusyDeferralMs = 15_000;
        private const long GrowthCheckIntervalMs = 30_000;
        private const long ManagedGrowthBytes = 8 * 1024 * 1024;
        private const long PrivateGrowthBytes = 24 * 1024 * 1024;

        private readonly Func<MemorySnapshot> readMemory;
        private long? lastTrimMs;
        private long deferUntilMs;
        private long nextGrowthCheckMs;
        private MemorySnapshot baseline;

        internal MemoryTrimPolicy(Func<MemorySnapshot> readMemory)
        {
            this.readMemory = readMemory;
        }

        internal bool ShouldTrim(long nowMs, bool force, bool gpuSleep, bool busy, bool lowPower)
        {
            if (force)
                return true;

            bool startupDue = !lastTrimMs.HasValue && nowMs >= StartupDelayMs;
            long trimIntervalMs = lowPower ? BatteryTrimIntervalMs : AcTrimIntervalMs;
            bool growthCheckDue = lastTrimMs.HasValue && nowMs - lastTrimMs.Value >= trimIntervalMs
                && nowMs >= nextGrowthCheckMs;
            if ((!startupDue && !gpuSleep && !growthCheckDue) || nowMs < deferUntilMs)
                return false;

            if (busy)
            {
                deferUntilMs = nowMs + BusyDeferralMs;
                return false;
            }

            if (startupDue || gpuSleep)
                return true;

            nextGrowthCheckMs = nowMs + GrowthCheckIntervalMs;
            var current = readMemory();
            bool grew = current.ManagedBytes - baseline.ManagedBytes >= ManagedGrowthBytes
                || current.PrivateBytes - baseline.PrivateBytes >= PrivateGrowthBytes;
            // A lower plateau after natural GC is a better reference for future growth.
            baseline = new MemorySnapshot(
                Math.Min(baseline.ManagedBytes, current.ManagedBytes),
                baseline.PrivateBytes.HasValue && current.PrivateBytes.HasValue
                    ? Math.Min(baseline.PrivateBytes.Value, current.PrivateBytes.Value)
                    : baseline.PrivateBytes ?? current.PrivateBytes);
            return grew;
        }

        internal void RecordTrim(long nowMs)
        {
            baseline = readMemory();
            lastTrimMs = nowMs;
            deferUntilMs = 0;
            nextGrowthCheckMs = 0;
        }

        internal static void TrimProcess()
        {
            System.Runtime.GCSettings.LargeObjectHeapCompactionMode = System.Runtime.GCLargeObjectHeapCompactionMode.CompactOnce;
            GC.Collect(2, GCCollectionMode.Forced, true, true);
            GC.WaitForPendingFinalizers();
            GC.Collect(2, GCCollectionMode.Optimized, true, true);
            SetProcessWorkingSetSize(GetCurrentProcess(), new IntPtr(-1), new IntPtr(-1));
        }

        internal static MemorySnapshot ReadProcessMemory()
        {
            long? privateBytes = null;
            uint size = (uint)Marshal.SizeOf<ProcessMemoryCountersEx>();
            if (K32GetProcessMemoryInfo(GetCurrentProcess(), out var counters, size))
                privateBytes = (long)counters.PrivateUsage.ToUInt64();
            return new MemorySnapshot(GC.GetTotalMemory(false), privateBytes);
        }

        internal readonly struct MemorySnapshot
        {
            internal readonly long ManagedBytes;
            internal readonly long? PrivateBytes;

            internal MemorySnapshot(long managedBytes, long? privateBytes)
            {
                ManagedBytes = managedBytes;
                PrivateBytes = privateBytes;
            }
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct ProcessMemoryCountersEx
        {
            public uint Size;
            public uint PageFaultCount;
            public UIntPtr PeakWorkingSetSize;
            public UIntPtr WorkingSetSize;
            public UIntPtr QuotaPeakPagedPoolUsage;
            public UIntPtr QuotaPagedPoolUsage;
            public UIntPtr QuotaPeakNonPagedPoolUsage;
            public UIntPtr QuotaNonPagedPoolUsage;
            public UIntPtr PagefileUsage;
            public UIntPtr PeakPagefileUsage;
            public UIntPtr PrivateUsage;
        }

        [DllImport("kernel32.dll")]
        private static extern IntPtr GetCurrentProcess();

        [DllImport("kernel32.dll")]
        private static extern bool K32GetProcessMemoryInfo(IntPtr process, out ProcessMemoryCountersEx counters, uint size);

        [DllImport("kernel32.dll")]
        private static extern bool SetProcessWorkingSetSize(IntPtr process, IntPtr minimum, IntPtr maximum);
    }
}
