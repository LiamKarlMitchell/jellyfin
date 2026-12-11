using System;
using MediaBrowser.Common.Configuration;
using MediaBrowser.Controller.Extensions;
using MediaBrowser.Controller.IO;
using MediaBrowser.Controller.MediaEncoding;
using MediaBrowser.Model.Configuration;
using MediaBrowser.Model.Entities;
using Microsoft.Extensions.Configuration;
using Moq;
using Xunit;

namespace Jellyfin.Controller.Tests.MediaEncoding
{
    public class FFmpegTargetOsTests
    {
        private static IConfiguration Config(string? targetOs)
        {
            var config = new Mock<IConfiguration>();
            config.Setup(c => c[MediaBrowser.Controller.Extensions.ConfigurationExtensions.FfmpegTargetOsKey]).Returns(targetOs);
            return config.Object;
        }

        [Fact]
        public void TargetOs_Unset_FollowsHost()
        {
            var config = Config(null);
            Assert.Equal(OperatingSystem.IsWindows(), config.IsFFmpegTargetWindows());
            Assert.Equal(OperatingSystem.IsLinux(), config.IsFFmpegTargetLinux());
            Assert.Equal(OperatingSystem.IsMacOS(), config.IsFFmpegTargetMacOS());
        }

        [Theory]
        [InlineData("windows", true, false, false)]
        [InlineData(" Windows ", true, false, false)]
        [InlineData("linux", false, true, false)]
        [InlineData("macos", false, false, true)]
        public void TargetOs_Set_OverridesHost(string value, bool windows, bool linux, bool macos)
        {
            var config = Config(value);
            Assert.Equal(windows, config.IsFFmpegTargetWindows());
            Assert.Equal(linux, config.IsFFmpegTargetLinux());
            Assert.Equal(macos, config.IsFFmpegTargetMacOS());
        }

        [Theory]
        [InlineData("windows", " -hwaccel d3d11va -threads 2")]
        [InlineData("linux", null)]
        public void AmfDecoder_DependsOnTargetOs(string targetOs, string? expected)
        {
            var mediaEncoder = new Mock<IMediaEncoder>();
            mediaEncoder.Setup(m => m.SupportsHwaccel("d3d11va")).Returns(true);
            var helper = new EncodingHelper(
                Mock.Of<IApplicationPaths>(),
                mediaEncoder.Object,
                Mock.Of<ISubtitleEncoder>(),
                Config(targetOs),
                Mock.Of<MediaBrowser.Common.Configuration.IConfigurationManager>(),
                Mock.Of<IPathManager>());

            var options = new EncodingOptions
            {
                HardwareAccelerationType = HardwareAccelerationType.amf,
                HardwareDecodingCodecs = new[] { "h264" }
            };
            var stream = new MediaStream { Codec = "h264", PixelFormat = "yuv420p", Type = MediaStreamType.Video };
            var state = new EncodingJobInfo(TranscodingJobType.Hls) { VideoStream = stream };

            Assert.Equal(expected, helper.GetAmfVidDecoder(state, options, stream, 8));
            Assert.Equal(targetOs == "windows", helper.IsFFmpegTargetWindows());
        }
    }
}
