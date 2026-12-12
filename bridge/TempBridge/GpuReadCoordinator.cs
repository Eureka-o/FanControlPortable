using System;
using System.Diagnostics;
using System.Linq;
using System.Threading;

namespace FanControl.TempBridge
{
    internal sealed class GpuReadCoordinator
    {
        private const int ProbeIntervalSeconds = 10;
        private const int DeepIdleProbeIntervalSeconds = 30;
        private const int IdleSamplesToSleep = 3;
        private const int DeepIdleSamplesThreshold = IdleSamplesToSleep * 2;
        private const long SlowProbeLogThresholdMs = 200;

        private readonly object stateLock = new object();
        private readonly Func<long> timestamp;
        private readonly Func<WaitCallback, bool> queueProbe;
        private readonly Func<GpuProbeTiming, GpuActivityStatus> detect;
        private long? lastProbeAt;
        private int idleSamples;
        private bool gpuPollingActive;
        private bool lastHasDiscreteGpu;
        private string lastDetail = string.Empty;
        private bool probeRunning;
        private int probeGeneration;

        internal GpuReadCoordinator(
            Func<long> timestamp = null,
            Func<WaitCallback, bool> queueProbe = null,
            Func<GpuProbeTiming, GpuActivityStatus> detect = null)
        {
            this.timestamp = timestamp ?? Stopwatch.GetTimestamp;
            this.queueProbe = queueProbe ?? ThreadPool.QueueUserWorkItem;
            var wmiFallback = new GpuWmiFallback();
            this.detect = detect ?? (timing => GpuActivityDetector.Detect(timing, wmiFallback));
        }

        public bool ShouldPollGpu(HardwareProfile profile, Action<string> log)
        {
            bool integratedOnlyProfile = IsKnownIntegratedOnlyProfile(profile);
            if (integratedOnlyProfile)
            {
                lock (stateLock)
                {
                    if (lastHasDiscreteGpu)
                    {
                        probeGeneration++;
                        lastProbeAt = null;
                    }
                    lastHasDiscreteGpu = false;
                    lastDetail = "integrated GPU profile";
                    gpuPollingActive = true;
                    idleSamples = 0;
                }
                return true;
            }

            bool shouldQueueProbe = false;
            bool cachedGpuPollingActive;
            int generation = 0;
            long now = timestamp();
            lock (stateLock)
            {
                lastHasDiscreteGpu = true;
                int probeIntervalSeconds = (!gpuPollingActive && idleSamples >= DeepIdleSamplesThreshold)
                    ? DeepIdleProbeIntervalSeconds
                    : ProbeIntervalSeconds;
                if (!probeRunning && (!lastProbeAt.HasValue
                    || now - lastProbeAt.Value >= probeIntervalSeconds * Stopwatch.Frequency))
                {
                    lastProbeAt = now;
                    probeRunning = true;
                    generation = probeGeneration;
                    shouldQueueProbe = true;
                }
                cachedGpuPollingActive = gpuPollingActive;
            }

            if (shouldQueueProbe)
            {
                bool queued = false;
                try
                {
                    queued = queueProbe(_ => ProbeGpuActivity(log, generation));
                }
                finally
                {
                    if (!queued)
                    {
                        lock (stateLock)
                        {
                            probeRunning = false;
                        }
                    }
                }
            }

            return cachedGpuPollingActive;
        }

        public bool LastHasDiscreteGpu
        {
            get
            {
                lock (stateLock)
                {
                    return lastHasDiscreteGpu;
                }
            }
        }

        public string LastDetail
        {
            get
            {
                lock (stateLock)
                {
                    return lastDetail;
                }
            }
        }

        public bool IsProbeRunning
        {
            get
            {
                lock (stateLock)
                {
                    return probeRunning;
                }
            }
        }

        private void ProbeGpuActivity(Action<string> log, int generation)
        {
            lock (stateLock)
            {
                if (generation != probeGeneration)
                {
                    probeRunning = false;
                    return;
                }
            }

            GpuProbeTiming timing = null;
            GpuActivityStatus status;
            try
            {
                timing = log != null ? new GpuProbeTiming() : null;
                status = detect(timing);
            }
            catch (Exception ex)
            {
                status = new GpuActivityStatus
                {
                    HasDiscreteGpu = true,
                    Detail = "GPU activity unavailable: " + ex.Message
                };
            }

            bool changed = false;
            bool pollingActive = false;
            string detail = status.Detail ?? string.Empty;
            string timingDetail = timing?.Finish(SlowProbeLogThresholdMs);
            lock (stateLock)
            {
                probeRunning = false;
                if (generation == probeGeneration)
                {
                    lastDetail = detail;
                    bool wasActive = gpuPollingActive;
                    if (status.IsActive == false)
                    {
                        idleSamples = Math.Min(idleSamples + 1, DeepIdleSamplesThreshold);
                        if (idleSamples >= IdleSamplesToSleep)
                            gpuPollingActive = false;
                    }
                    else if (status.IsActive == true)
                    {
                        idleSamples = 0;
                        gpuPollingActive = true;
                    }
                    else if (gpuPollingActive)
                    {
                        idleSamples = 0;
                    }
                    changed = wasActive != gpuPollingActive;
                    pollingActive = gpuPollingActive;
                }
            }

            if (changed && log != null)
            {
                log("GPU auto read " + (pollingActive ? "enabled" : "paused") + ": " + detail);
            }

            if (timingDetail != null)
            {
                log("Slow GPU activity probe (" + timingDetail + "): " + detail);
            }
        }

        private static bool IsKnownIntegratedOnlyProfile(HardwareProfile profile)
        {
            return profile != null &&
                profile.GpuDevices != null &&
                profile.GpuDevices.Length > 0 &&
                !profile.GpuDevices.Any(device => device.Discrete);
        }
    }
}
