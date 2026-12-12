using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Threading;

namespace FanControl.TempBridge
{
    internal static class GpuProbePolicySelfTest
    {
        internal static void Run()
        {
            TestWmiFallback();
            TestCoordinator();
            TestTiming();
            Console.WriteLine("GPU probe policy self-test OK");
        }

        private static void TestWmiFallback()
        {
            long now = 0;
            int attempts = 0;
            var fallback = new GpuWmiFallback(() => now);
            Func<List<string>> fail = () =>
            {
                attempts++;
                throw new InvalidOperationException("simulated WMI failure");
            };

            Assert(!fallback.TryRead(fail, out _, out _), "WMI failure should be unavailable");
            Assert(!fallback.TryRead(fail, out _, out _), "Two successive failures should enable backoff");
            for (int delay = 15; delay <= 60; delay *= 2)
            {
                int previousAttempts = attempts;
                now += delay * Stopwatch.Frequency - 1;
                Assert(!fallback.TryRead(fail, out _, out var detail) && detail.Contains("deferred")
                    && attempts == previousAttempts, "WMI should back off between failures");
                now++;
                Assert(!fallback.TryRead(fail, out _, out _) && attempts == previousAttempts + 1,
                    "WMI should retry after the backoff");
            }

            now += 60 * Stopwatch.Frequency;
            Assert(fallback.TryRead(() => new List<string>(), out var engines, out _) && engines.Count == 0,
                "WMI recovery may return a successful empty sample at the backoff cap");
            int attemptsBeforeRecovery = attempts;
            fallback.TryRead(fail, out _, out _);
            fallback.TryRead(fail, out _, out _);
            Assert(attempts == attemptsBeforeRecovery + 2, "WMI success should clear the failure streak");
        }

        private static void TestCoordinator()
        {
            long now = 0;
            WaitCallback queued = null;
            bool? active = null;
            int detected = 0;
            var coordinator = new GpuReadCoordinator(() => now,
                callback =>
                {
                    Assert(queued == null, "Only one GPU probe may run or be queued");
                    queued = callback;
                    return true;
                },
                _ =>
                {
                    detected++;
                    return new GpuActivityStatus { HasDiscreteGpu = true, IsActive = active };
                });
            var integrated = new HardwareProfile { GpuDevices = new[] { new HardwareGpuDevice() } };

            void Complete(bool? result)
            {
                Assert(queued != null && coordinator.IsProbeRunning, "Expected a scheduled probe");
                var callback = queued;
                queued = null;
                active = result;
                callback(null);
            }

            bool Sample(bool? result)
            {
                now += 10 * Stopwatch.Frequency;
                coordinator.ShouldPollGpu(null, null);
                Complete(result);
                return coordinator.ShouldPollGpu(null, null);
            }

            Assert(!coordinator.ShouldPollGpu(null, null), "Automatic polling starts paused");
            now += 60 * Stopwatch.Frequency;
            Assert(coordinator.ShouldPollGpu(integrated, null) && coordinator.IsProbeRunning,
                "An integrated profile must poll without releasing the in-flight probe slot");
            Assert(coordinator.ShouldPollGpu(null, null), "A profile change must preserve the running probe slot");
            Complete(false);
            Assert(detected == 0 && !coordinator.IsProbeRunning, "A discarded queued probe must release its slot without probing");
            Assert(coordinator.ShouldPollGpu(integrated, null) && queued == null, "Integrated-only polling needs no probe");

            Assert(Sample(true), "One active sample should resume polling");
            Assert(Sample(false) && Sample(false), "Two idle samples should keep polling active");
            Assert(Sample(null), "Unavailable activity should preserve active polling");
            Assert(Sample(false) && Sample(false) && !Sample(false), "Three confirmed idle samples should pause polling");
            Assert(!Sample(false) && !Sample(false) && !Sample(false), "Confirmed idle samples should build up to deep idle");

            now += 10 * Stopwatch.Frequency;
            Assert(!coordinator.ShouldPollGpu(null, null) && queued == null, "Deep idle should retain the longer interval");
            now += 20 * Stopwatch.Frequency;
            coordinator.ShouldPollGpu(null, null);
            Complete(null);
            now += 10 * Stopwatch.Frequency;
            Assert(!coordinator.ShouldPollGpu(null, null) && queued == null, "Unavailable activity should preserve deep idle cadence");
        }

        private static void TestTiming()
        {
            var timing = new GpuProbeTiming();
            timing.BeginStage("test");
            string result = timing.Finish(0);
            Assert(result.Contains("total wall=") && result.Contains("test wall=")
                && result.Contains("threadCpu=") && !result.Contains("threadCpu=n/a"),
                "Timing must include both wall time and measured worker thread CPU time");
        }

        private static void Assert(bool condition, string message)
        {
            if (!condition)
                throw new InvalidOperationException(message);
        }
    }
}
