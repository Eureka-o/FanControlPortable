using System;
using System.Collections.Generic;
using System.Globalization;
using System.Text;

namespace FanControl.TempBridge
{
    internal static class BridgeJson
    {
        public static string SerializeResponse(Response response)
        {
            if (response == null)
            {
                return "null";
            }

            var sb = new StringBuilder(512);
            sb.Append("{\"Success\":");
            AppendBool(sb, response.Success);
            sb.Append(",\"Error\":");
            AppendStringOrNull(sb, response.Error);
            sb.Append(",\"Data\":");
            AppendTemperatureData(sb, response.Data);
            sb.Append('}');
            return sb.ToString();
        }

        public static string SerializeHardwareProfile(HardwareProfile profile)
        {
            if (profile == null)
            {
                return "null";
            }

            var sb = new StringBuilder(512);
            sb.Append("{\r\n");
            sb.Append("  \"SchemaVersion\": ");
            sb.Append(profile.SchemaVersion.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\r\n  \"GeneratedAt\": ");
            AppendStringOrNull(sb, profile.GeneratedAt);
            sb.Append(",\r\n  \"Signature\": ");
            AppendStringOrNull(sb, profile.Signature);
            sb.Append(",\r\n  \"PreferredGpuProbe\": ");
            AppendStringOrNull(sb, profile.PreferredGpuProbe);
            sb.Append(",\r\n  \"GpuDevices\": ");
            if (profile.GpuDevices == null)
            {
                sb.Append("null");
            }
            else if (profile.GpuDevices.Length == 0)
            {
                sb.Append("[]");
            }
            else
            {
                sb.Append("[\r\n");
                for (int i = 0; i < profile.GpuDevices.Length; i++)
                {
                    if (i > 0)
                    {
                        sb.Append(",\r\n");
                    }

                    var device = profile.GpuDevices[i];
                    if (device == null)
                    {
                        sb.Append("    null");
                        continue;
                    }

                    sb.Append("    {\r\n");
                    sb.Append("      \"Name\": ");
                    AppendStringOrNull(sb, device.Name);
                    sb.Append(",\r\n      \"Vendor\": ");
                    AppendStringOrNull(sb, device.Vendor);
                    sb.Append(",\r\n      \"PnpDeviceId\": ");
                    AppendStringOrNull(sb, device.PnpDeviceId);
                    sb.Append(",\r\n      \"Luid\": ");
                    AppendStringOrNull(sb, device.Luid);
                    sb.Append(",\r\n      \"Discrete\": ");
                    AppendBool(sb, device.Discrete);
                    sb.Append("\r\n    }");
                }
                sb.Append("\r\n  ]");
            }
            sb.Append("\r\n}");
            return sb.ToString();
        }

        public static Command DeserializeCommand(string json)
        {
            if (string.IsNullOrWhiteSpace(json))
            {
                return null;
            }

            var reader = new JsonReader(json);
            if (reader.TryReadNull())
            {
                reader.EnsureEnd();
                return null;
            }

            var command = new Command();
            reader.ReadObject((key, r) =>
            {
                if (string.Equals(key, "Type", StringComparison.OrdinalIgnoreCase))
                {
                    command.Type = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "Data", StringComparison.OrdinalIgnoreCase))
                {
                    command.Data = r.ReadStringOrNull();
                }
                else
                {
                    r.SkipValue();
                }
            });
            reader.EnsureEnd();
            return command;
        }

        public static TemperatureSelection DeserializeTemperatureSelection(string json)
        {
            if (string.IsNullOrWhiteSpace(json))
            {
                return null;
            }

            var reader = new JsonReader(json);
            if (reader.TryReadNull())
            {
                reader.EnsureEnd();
                return null;
            }

            var selection = new TemperatureSelection();
            reader.ReadObject((key, r) =>
            {
                if (string.Equals(key, "TempSource", StringComparison.OrdinalIgnoreCase))
                {
                    selection.TempSource = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "GpuDevice", StringComparison.OrdinalIgnoreCase))
                {
                    selection.GpuDevice = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "CpuSensor", StringComparison.OrdinalIgnoreCase))
                {
                    selection.CpuSensor = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "GpuSensor", StringComparison.OrdinalIgnoreCase))
                {
                    selection.GpuSensor = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "CpuPowerSensor", StringComparison.OrdinalIgnoreCase))
                {
                    selection.CpuPowerSensor = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "GpuPowerSensor", StringComparison.OrdinalIgnoreCase))
                {
                    selection.GpuPowerSensor = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "GpuReadMode", StringComparison.OrdinalIgnoreCase))
                {
                    selection.GpuReadMode = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "GpuLowPowerProtection", StringComparison.OrdinalIgnoreCase))
                {
                    selection.GpuLowPowerProtection = r.ReadBool();
                }
                else if (string.Equals(key, "OmitSensorLists", StringComparison.OrdinalIgnoreCase))
                {
                    selection.OmitSensorLists = r.ReadBool();
                }
                else if (string.Equals(key, "ForcePollGpu", StringComparison.OrdinalIgnoreCase))
                {
                    selection.ForcePollGpu = r.ReadBool();
                }
                else if (string.Equals(key, "LowPowerMode", StringComparison.OrdinalIgnoreCase))
                {
                    selection.LowPowerMode = r.ReadBool();
                }
                else
                {
                    r.SkipValue();
                }
            });
            reader.EnsureEnd();
            return selection;
        }

        public static HardwareProfile DeserializeHardwareProfile(string json)
        {
            if (string.IsNullOrWhiteSpace(json))
            {
                return null;
            }

            var reader = new JsonReader(json);
            if (reader.TryReadNull())
            {
                reader.EnsureEnd();
                return null;
            }

            var profile = new HardwareProfile();
            reader.ReadObject((key, r) =>
            {
                if (string.Equals(key, "SchemaVersion", StringComparison.OrdinalIgnoreCase))
                {
                    profile.SchemaVersion = r.ReadInt32();
                }
                else if (string.Equals(key, "GeneratedAt", StringComparison.OrdinalIgnoreCase))
                {
                    profile.GeneratedAt = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "Signature", StringComparison.OrdinalIgnoreCase))
                {
                    profile.Signature = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "PreferredGpuProbe", StringComparison.OrdinalIgnoreCase))
                {
                    profile.PreferredGpuProbe = r.ReadStringOrNull();
                }
                else if (string.Equals(key, "GpuDevices", StringComparison.OrdinalIgnoreCase))
                {
                    profile.GpuDevices = ReadHardwareGpuDevices(r);
                }
                else
                {
                    r.SkipValue();
                }
            });
            reader.EnsureEnd();
            return profile;
        }

        private static HardwareGpuDevice[] ReadHardwareGpuDevices(JsonReader reader)
        {
            if (reader.TryReadNull())
            {
                return null;
            }

            var list = new List<HardwareGpuDevice>();
            reader.ReadArray(r =>
            {
                if (r.TryReadNull())
                {
                    list.Add(null);
                    return;
                }

                var device = new HardwareGpuDevice();
                r.ReadObject((key, dr) =>
                {
                    if (string.Equals(key, "Name", StringComparison.OrdinalIgnoreCase))
                    {
                        device.Name = dr.ReadStringOrNull();
                    }
                    else if (string.Equals(key, "Vendor", StringComparison.OrdinalIgnoreCase))
                    {
                        device.Vendor = dr.ReadStringOrNull();
                    }
                    else if (string.Equals(key, "PnpDeviceId", StringComparison.OrdinalIgnoreCase))
                    {
                        device.PnpDeviceId = dr.ReadStringOrNull();
                    }
                    else if (string.Equals(key, "Luid", StringComparison.OrdinalIgnoreCase))
                    {
                        device.Luid = dr.ReadStringOrNull();
                    }
                    else if (string.Equals(key, "Discrete", StringComparison.OrdinalIgnoreCase))
                    {
                        device.Discrete = dr.ReadBool();
                    }
                    else
                    {
                        dr.SkipValue();
                    }
                });
                list.Add(device);
            });
            return list.ToArray();
        }

        private static void AppendTemperatureData(StringBuilder sb, TemperatureData data)
        {
            if (data == null)
            {
                sb.Append("null");
                return;
            }

            sb.Append("{\"CpuTemp\":");
            sb.Append(data.CpuTemp.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"GpuTemp\":");
            sb.Append(data.GpuTemp.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"CpuPowerWatts\":");
            AppendDouble(sb, data.CpuPowerWatts);
            sb.Append(",\"GpuPowerWatts\":");
            AppendDouble(sb, data.GpuPowerWatts);
            sb.Append(",\"GpuReadState\":");
            AppendStringOrNull(sb, data.GpuReadState);
            sb.Append(",\"MaxTemp\":");
            sb.Append(data.MaxTemp.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"ControlTemp\":");
            sb.Append(data.ControlTemp.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"ControlSource\":");
            AppendStringOrNull(sb, data.ControlSource);
            sb.Append(",\"SelectedGpuDevice\":");
            AppendStringOrNull(sb, data.SelectedGpuDevice);
            sb.Append(",\"CpuModel\":");
            AppendStringOrNull(sb, data.CpuModel);
            sb.Append(",\"GpuModel\":");
            AppendStringOrNull(sb, data.GpuModel);
            sb.Append(",\"GpuMonitoringActive\":");
            AppendBool(sb, data.GpuMonitoringActive);

            if (data.CpuSensors != null)
            {
                sb.Append(",\"CpuSensors\":");
                AppendTemperatureSensors(sb, data.CpuSensors);
            }
            if (data.GpuSensors != null)
            {
                sb.Append(",\"GpuSensors\":");
                AppendTemperatureSensors(sb, data.GpuSensors);
            }
            if (data.CpuPowerSensors != null)
            {
                sb.Append(",\"CpuPowerSensors\":");
                AppendPowerSensors(sb, data.CpuPowerSensors);
            }
            if (data.GpuPowerSensors != null)
            {
                sb.Append(",\"GpuPowerSensors\":");
                AppendPowerSensors(sb, data.GpuPowerSensors);
            }
            if (data.GpuDevices != null)
            {
                sb.Append(",\"GpuDevices\":");
                AppendTemperatureGpuDevices(sb, data.GpuDevices);
            }

            sb.Append(",\"UpdateTime\":");
            sb.Append(data.UpdateTime.ToString(CultureInfo.InvariantCulture));
            sb.Append(",\"Success\":");
            AppendBool(sb, data.Success);
            sb.Append(",\"Error\":");
            AppendStringOrNull(sb, data.Error);
            sb.Append('}');
        }

        private static void AppendTemperatureSensors(StringBuilder sb, TemperatureSensor[] sensors)
        {
            if (sensors == null)
            {
                sb.Append("null");
                return;
            }

            sb.Append('[');
            for (int i = 0; i < sensors.Length; i++)
            {
                if (i > 0)
                {
                    sb.Append(',');
                }
                var sensor = sensors[i];
                if (sensor == null)
                {
                    sb.Append("null");
                    continue;
                }
                sb.Append("{\"Key\":");
                AppendStringOrNull(sb, sensor.Key);
                sb.Append(",\"Name\":");
                AppendStringOrNull(sb, sensor.Name);
                sb.Append(",\"Value\":");
                sb.Append(sensor.Value.ToString(CultureInfo.InvariantCulture));
                sb.Append('}');
            }
            sb.Append(']');
        }

        private static void AppendPowerSensors(StringBuilder sb, PowerSensor[] sensors)
        {
            if (sensors == null)
            {
                sb.Append("null");
                return;
            }

            sb.Append('[');
            for (int i = 0; i < sensors.Length; i++)
            {
                if (i > 0)
                {
                    sb.Append(',');
                }
                var sensor = sensors[i];
                if (sensor == null)
                {
                    sb.Append("null");
                    continue;
                }
                sb.Append("{\"Key\":");
                AppendStringOrNull(sb, sensor.Key);
                sb.Append(",\"Name\":");
                AppendStringOrNull(sb, sensor.Name);
                sb.Append(",\"Value\":");
                AppendDouble(sb, sensor.Value);
                sb.Append('}');
            }
            sb.Append(']');
        }

        private static void AppendTemperatureGpuDevices(StringBuilder sb, TemperatureGpuDevice[] devices)
        {
            if (devices == null)
            {
                sb.Append("null");
                return;
            }

            sb.Append('[');
            for (int i = 0; i < devices.Length; i++)
            {
                if (i > 0)
                {
                    sb.Append(',');
                }
                var device = devices[i];
                if (device == null)
                {
                    sb.Append("null");
                    continue;
                }
                sb.Append("{\"Key\":");
                AppendStringOrNull(sb, device.Key);
                sb.Append(",\"Name\":");
                AppendStringOrNull(sb, device.Name);
                sb.Append(",\"Vendor\":");
                AppendStringOrNull(sb, device.Vendor);
                sb.Append(",\"Sensors\":");
                AppendTemperatureSensors(sb, device.Sensors);
                sb.Append(",\"PowerSensors\":");
                AppendPowerSensors(sb, device.PowerSensors);
                sb.Append('}');
            }
            sb.Append(']');
        }

        private static void AppendBool(StringBuilder sb, bool value)
        {
            sb.Append(value ? "true" : "false");
        }

        private static void AppendDouble(StringBuilder sb, double value)
        {
            if (double.IsNaN(value) || double.IsInfinity(value))
            {
                sb.Append("0.0");
                return;
            }
            sb.Append(value.ToString("R", CultureInfo.InvariantCulture));
        }

        private static void AppendStringOrNull(StringBuilder sb, string value)
        {
            if (value == null)
            {
                sb.Append("null");
                return;
            }

            sb.Append('"');
            for (int i = 0; i < value.Length; i++)
            {
                char c = value[i];
                switch (c)
                {
                    case '"':
                        sb.Append("\\\"");
                        break;
                    case '\\':
                        sb.Append("\\\\");
                        break;
                    case '\b':
                        sb.Append("\\b");
                        break;
                    case '\f':
                        sb.Append("\\f");
                        break;
                    case '\n':
                        sb.Append("\\n");
                        break;
                    case '\r':
                        sb.Append("\\r");
                        break;
                    case '\t':
                        sb.Append("\\t");
                        break;
                    default:
                        if (c < 0x20)
                        {
                            sb.Append("\\u");
                            sb.Append(((int)c).ToString("x4", CultureInfo.InvariantCulture));
                        }
                        else
                        {
                            sb.Append(c);
                        }
                        break;
                }
            }
            sb.Append('"');
        }

        public static void RunSelfTest()
        {
            var cmd = DeserializeCommand("\uFEFF{\"type\":\"GetTemperature\",\"data\":\"{\\\"tempSource\\\":\\\"gpu\\\",\\\"forcePollGpu\\\":true}\",\"extra\":[1,{\"a\":null}]}");
            if (cmd == null || cmd.Type != "GetTemperature" || cmd.Data != "{\"tempSource\":\"gpu\",\"forcePollGpu\":true}")
            {
                throw new InvalidOperationException("Command round-trip failed");
            }

            var sel = DeserializeTemperatureSelection(cmd.Data);
            if (sel == null || sel.TempSource != "gpu" || !sel.ForcePollGpu || !sel.GpuLowPowerProtection || sel.GpuDevice != "auto" || sel.OmitSensorLists || sel.LowPowerMode)
            {
                throw new InvalidOperationException("TemperatureSelection default preservation failed");
            }

            var selFalse = DeserializeTemperatureSelection("{\"gpuLowPowerProtection\":false,\"omitSensorLists\":true,\"lowPowerMode\":true,\"cpuSensor\":\"cpu/\\u4e2d\\u6587/a\\\"b\\\\c\"}");
            if (selFalse == null || selFalse.GpuLowPowerProtection || !selFalse.OmitSensorLists || !selFalse.LowPowerMode || selFalse.CpuSensor != "cpu/中文/a\"b\\c")
            {
                throw new InvalidOperationException("TemperatureSelection bool/escape parsing failed");
            }

            var omittedResp = new Response
            {
                Success = true,
                Error = string.Empty,
                Data = new TemperatureData
                {
                    CpuTemp = 54,
                    GpuTemp = 41,
                    CpuPowerWatts = 18.5,
                    GpuPowerWatts = double.NaN,
                    CpuModel = "Intel Core Ultra \"5\"\nLine2",
                    CpuSensors = null,
                    GpuSensors = null,
                    CpuPowerSensors = null,
                    GpuPowerSensors = null,
                    GpuDevices = null,
                    Success = true,
                }
            };
            string omittedJson = SerializeResponse(omittedResp);
            if (omittedJson.IndexOf("\"CpuSensors\"", StringComparison.Ordinal) >= 0 ||
                omittedJson.IndexOf("\"GpuDevices\"", StringComparison.Ordinal) >= 0 ||
                omittedJson.IndexOf("\"GpuPowerWatts\":0.0", StringComparison.Ordinal) < 0 ||
                omittedJson.IndexOf("Intel Core Ultra \\\"5\\\"\\nLine2", StringComparison.Ordinal) < 0)
            {
                throw new InvalidOperationException("Response omit/escape serialization failed: " + omittedJson);
            }

            var profile = new HardwareProfile
            {
                SchemaVersion = HardwareProfile.CurrentSchemaVersion,
                GeneratedAt = "2026-12-06T05:00:00Z",
                Signature = "sig-1",
                PreferredGpuProbe = "nvml",
                GpuDevices = new[]
                {
                    new HardwareGpuDevice
                    {
                        Name = "NVIDIA GeForce RTX 5060",
                        Vendor = "nvidia",
                        PnpDeviceId = "PCI\\VEN_10DE&DEV_0001",
                        Luid = "00000000_00012345",
                        Discrete = true,
                    }
                }
            };
            string profileJson = SerializeHardwareProfile(profile);
            var parsedProfile = DeserializeHardwareProfile(profileJson);
            if (parsedProfile == null ||
                parsedProfile.SchemaVersion != HardwareProfile.CurrentSchemaVersion ||
                parsedProfile.Signature != "sig-1" ||
                parsedProfile.GpuDevices == null ||
                parsedProfile.GpuDevices.Length != 1 ||
                parsedProfile.GpuDevices[0].PnpDeviceId != "PCI\\VEN_10DE&DEV_0001" ||
                !parsedProfile.GpuDevices[0].Discrete)
            {
                throw new InvalidOperationException("HardwareProfile round-trip failed");
            }

            bool rejectedMalformed = false;
            try
            {
                DeserializeCommand("{bad json");
            }
            catch (FormatException)
            {
                rejectedMalformed = true;
            }
            if (!rejectedMalformed)
            {
                throw new InvalidOperationException("Malformed JSON was not rejected");
            }

            Console.WriteLine("Bridge JSON self-test OK");
        }

        private sealed class JsonReader
        {
            private readonly string text;
            private int pos;

            public JsonReader(string text)
            {
                this.text = text ?? string.Empty;
                this.pos = this.text.Length > 0 && this.text[0] == '\uFEFF' ? 1 : 0;
            }

            public void EnsureEnd()
            {
                SkipWhitespace();
                if (pos != text.Length)
                {
                    throw new FormatException("Unexpected trailing JSON content at position " + pos);
                }
            }

            public bool TryReadNull()
            {
                SkipWhitespace();
                if (pos + 4 <= text.Length &&
                    text[pos] == 'n' && text[pos + 1] == 'u' && text[pos + 2] == 'l' && text[pos + 3] == 'l')
                {
                    pos += 4;
                    return true;
                }
                return false;
            }

            public void ReadObject(Action<string, JsonReader> onProperty)
            {
                SkipWhitespace();
                Expect('{');
                SkipWhitespace();
                if (Peek('}'))
                {
                    pos++;
                    return;
                }

                while (true)
                {
                    SkipWhitespace();
                    string key = ReadString();
                    SkipWhitespace();
                    Expect(':');
                    onProperty(key, this);
                    SkipWhitespace();
                    if (Peek(','))
                    {
                        pos++;
                        continue;
                    }
                    if (Peek('}'))
                    {
                        pos++;
                        return;
                    }
                    throw new FormatException("Expected ',' or '}' in JSON object at position " + pos);
                }
            }

            public void ReadArray(Action<JsonReader> onElement)
            {
                SkipWhitespace();
                Expect('[');
                SkipWhitespace();
                if (Peek(']'))
                {
                    pos++;
                    return;
                }

                while (true)
                {
                    onElement(this);
                    SkipWhitespace();
                    if (Peek(','))
                    {
                        pos++;
                        continue;
                    }
                    if (Peek(']'))
                    {
                        pos++;
                        return;
                    }
                    throw new FormatException("Expected ',' or ']' in JSON array at position " + pos);
                }
            }

            public string ReadStringOrNull()
            {
                if (TryReadNull())
                {
                    return null;
                }
                return ReadString();
            }

            public string ReadString()
            {
                SkipWhitespace();
                Expect('"');
                var sb = new StringBuilder();
                while (pos < text.Length)
                {
                    char c = text[pos++];
                    if (c == '"')
                    {
                        return sb.ToString();
                    }
                    if (c == '\\')
                    {
                        if (pos >= text.Length)
                        {
                            throw new FormatException("Unterminated escape sequence in JSON string");
                        }
                        char esc = text[pos++];
                        switch (esc)
                        {
                            case '"': sb.Append('"'); break;
                            case '\\': sb.Append('\\'); break;
                            case '/': sb.Append('/'); break;
                            case 'b': sb.Append('\b'); break;
                            case 'f': sb.Append('\f'); break;
                            case 'n': sb.Append('\n'); break;
                            case 'r': sb.Append('\r'); break;
                            case 't': sb.Append('\t'); break;
                            case 'u':
                                if (pos + 4 > text.Length)
                                {
                                    throw new FormatException("Incomplete \\u escape in JSON string");
                                }
                                int codeUnit = 0;
                                for (int i = 0; i < 4; i++)
                                {
                                    int digit = ParseHexDigit(text[pos++]);
                                    if (digit < 0)
                                    {
                                        throw new FormatException("Invalid hex digit in \\u escape");
                                    }
                                    codeUnit = (codeUnit << 4) | digit;
                                }
                                sb.Append((char)codeUnit);
                                break;
                            default:
                                throw new FormatException("Invalid escape character in JSON string: \\" + esc);
                        }
                    }
                    else if (c < 0x20)
                    {
                        throw new FormatException("Unescaped control character in JSON string");
                    }
                    else
                    {
                        sb.Append(c);
                    }
                }
                throw new FormatException("Unterminated JSON string");
            }

            public bool ReadBool()
            {
                SkipWhitespace();
                if (pos + 4 <= text.Length &&
                    text[pos] == 't' && text[pos + 1] == 'r' && text[pos + 2] == 'u' && text[pos + 3] == 'e')
                {
                    pos += 4;
                    return true;
                }
                if (pos + 5 <= text.Length &&
                    text[pos] == 'f' && text[pos + 1] == 'a' && text[pos + 2] == 'l' && text[pos + 3] == 's' && text[pos + 4] == 'e')
                {
                    pos += 5;
                    return false;
                }
                throw new FormatException("Expected JSON boolean at position " + pos);
            }

            public int ReadInt32()
            {
                SkipWhitespace();
                int start = pos;
                if (pos < text.Length && text[pos] == '-')
                {
                    pos++;
                }
                int digitsStart = pos;
                while (pos < text.Length && text[pos] >= '0' && text[pos] <= '9')
                {
                    pos++;
                }
                if (pos == digitsStart)
                {
                    throw new FormatException("Expected JSON integer at position " + start);
                }
                int value;
                if (!int.TryParse(text.Substring(start, pos - start), NumberStyles.AllowLeadingSign, CultureInfo.InvariantCulture, out value))
                {
                    throw new FormatException("Invalid JSON integer at position " + start);
                }
                return value;
            }

            public void SkipValue()
            {
                SkipWhitespace();
                if (pos >= text.Length)
                {
                    throw new FormatException("Unexpected end of JSON input");
                }

                char c = text[pos];
                switch (c)
                {
                    case '{':
                        ReadObject((_, r) => r.SkipValue());
                        return;
                    case '[':
                        ReadArray(r => r.SkipValue());
                        return;
                    case '"':
                        ReadString();
                        return;
                    case 't':
                    case 'f':
                        ReadBool();
                        return;
                    case 'n':
                        if (!TryReadNull())
                        {
                            throw new FormatException("Invalid JSON literal at position " + pos);
                        }
                        return;
                    default:
                        SkipNumber();
                        return;
                }
            }

            private void SkipNumber()
            {
                int start = pos;
                if (pos < text.Length && text[pos] == '-')
                {
                    pos++;
                }
                int intDigits = pos;
                while (pos < text.Length && text[pos] >= '0' && text[pos] <= '9')
                {
                    pos++;
                }
                if (pos == intDigits)
                {
                    throw new FormatException("Unexpected character in JSON at position " + start);
                }
                if (pos < text.Length && text[pos] == '.')
                {
                    pos++;
                    int fracDigits = pos;
                    while (pos < text.Length && text[pos] >= '0' && text[pos] <= '9')
                    {
                        pos++;
                    }
                    if (pos == fracDigits)
                    {
                        throw new FormatException("Invalid JSON fractional number at position " + start);
                    }
                }
                if (pos < text.Length && (text[pos] == 'e' || text[pos] == 'E'))
                {
                    pos++;
                    if (pos < text.Length && (text[pos] == '+' || text[pos] == '-'))
                    {
                        pos++;
                    }
                    int expDigits = pos;
                    while (pos < text.Length && text[pos] >= '0' && text[pos] <= '9')
                    {
                        pos++;
                    }
                    if (pos == expDigits)
                    {
                        throw new FormatException("Invalid JSON exponent at position " + start);
                    }
                }
            }

            private void SkipWhitespace()
            {
                while (pos < text.Length)
                {
                    char c = text[pos];
                    if (c == ' ' || c == '\t' || c == '\r' || c == '\n')
                    {
                        pos++;
                    }
                    else
                    {
                        break;
                    }
                }
            }

            private bool Peek(char expected)
            {
                return pos < text.Length && text[pos] == expected;
            }

            private void Expect(char expected)
            {
                if (pos >= text.Length || text[pos] != expected)
                {
                    throw new FormatException("Expected '" + expected + "' in JSON at position " + pos);
                }
                pos++;
            }

            private static int ParseHexDigit(char c)
            {
                if (c >= '0' && c <= '9') return c - '0';
                if (c >= 'a' && c <= 'f') return c - 'a' + 10;
                if (c >= 'A' && c <= 'F') return c - 'A' + 10;
                return -1;
            }
        }
    }
}
