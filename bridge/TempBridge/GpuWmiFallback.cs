using System;
using System.Collections.Generic;
using System.Diagnostics;

namespace FanControl.TempBridge
{
    internal sealed class GpuWmiFallback
    {
        private const int FailuresBeforeBackoff = 2;
        private const int InitialBackoffSeconds = 15;
        private const int MaxBackoffSeconds = 60;
        private readonly Func<long> timestamp;
        private int failures;
        private long retryAt;

        internal GpuWmiFallback(Func<long> timestamp = null)
        {
            this.timestamp = timestamp ?? Stopwatch.GetTimestamp;
        }

        internal void Reset()
        {
            failures = 0;
            retryAt = 0;
        }

        internal bool TryRead(Func<List<string>> read, out List<string> engines, out string unavailableDetail)
        {
            if (timestamp() < retryAt)
            {
                engines = null;
                unavailableDetail = "GPU activity unavailable: WMI retry deferred";
                return false;
            }

            try
            {
                engines = read();
                unavailableDetail = string.Empty;
                Reset();
                return true;
            }
            catch (Exception ex)
            {
                failures = Math.Min(failures + 1, FailuresBeforeBackoff + 2);
                if (failures >= FailuresBeforeBackoff)
                {
                    int delay = Math.Min(MaxBackoffSeconds, InitialBackoffSeconds << (failures - FailuresBeforeBackoff));
                    retryAt = timestamp() + delay * Stopwatch.Frequency;
                }
                engines = null;
                unavailableDetail = "GPU activity unavailable: WMI probe failed: " + ex.Message;
                return false;
            }
        }
    }
}
