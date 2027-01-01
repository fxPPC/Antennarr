# Compile the Windows desktop installer from the x64 and ARM64 release payloads.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^v1\.[1234]\.(?:0|[1-9][0-9]*)(?:-beta\.[1-9][0-9]*)?\z')][string]$Version,
    [Parameter(Mandatory)][string]$Amd64PayloadZip,
    [Parameter(Mandatory)][string]$Arm64PayloadZip,
    [Parameter(Mandatory)][string]$OutputDir
)

$ErrorActionPreference = 'Stop'
$name = "antennarr-$Version-windows-universal"

function Expand-NativePayload($Archive, $Arch, $Machine, $Destination) {
    $zip = Get-Item -LiteralPath $Archive
    $expected = "antennarr-$Version-windows-$Arch.zip"
    if ($zip.Name -cne $expected) { throw "Expected $expected, received $($zip.Name)" }
    Expand-Archive -LiteralPath $zip.FullName -DestinationPath $Destination
    $description = Get-Content -LiteralPath (Join-Path $Destination 'README.txt') -TotalCount 1
    if ($description -cne "Antennarr $Version for desktop") { throw "Wrong release in $expected" }

    foreach ($relative in 'Antennarr.exe', 'antennarr-server.exe', 'media/bin/ffmpeg.exe', 'media/bin/ffprobe.exe') {
        $reader = [IO.BinaryReader]::new([IO.File]::OpenRead((Join-Path $Destination $relative)))
        try {
            if ($reader.ReadUInt16() -ne 0x5a4d) { throw "Invalid DOS header in $expected/$relative" }
            $reader.BaseStream.Position = 0x3c
            $reader.BaseStream.Position = $reader.ReadUInt32()
            if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne $Machine) {
                throw "Expected a native $Arch executable in $expected/$relative"
            }
        } finally {
            $reader.Dispose()
        }
    }
}

$recipe = Join-Path $PSScriptRoot 'native/Antennarr.iss'
$work = Join-Path ([IO.Path]::GetTempPath()) ("antennarr-installer-" + [guid]::NewGuid())
$null = New-Item -ItemType Directory -Path $work
try {
    $amd64 = Join-Path $work 'amd64'
    $arm64 = Join-Path $work 'arm64'
    $common = Join-Path $work 'common'
    Expand-NativePayload $Amd64PayloadZip 'amd64' 0x8664 $amd64
    Expand-NativePayload $Arm64PayloadZip 'arm64' 0xaa64 $arm64

    # Store identical files once, including the corresponding FFmpeg source archive.
    foreach ($file in Get-ChildItem -LiteralPath $amd64 -File -Recurse) {
        $relative = $file.FullName.Substring($amd64.Length + 1)
        $other = Join-Path $arm64 $relative
        if (!(Test-Path -LiteralPath $other -PathType Leaf)) { continue }
        if ($file.Length -ne (Get-Item -LiteralPath $other).Length) { continue }
        if ((Get-FileHash -LiteralPath $file.FullName).Hash -ne (Get-FileHash -LiteralPath $other).Hash) { continue }
        $shared = Join-Path $common $relative
        $null = [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($shared))
        Move-Item -LiteralPath $file.FullName -Destination $shared
        Remove-Item -LiteralPath $other
    }

    $setup = Join-Path $work 'innosetup-6.7.3.exe'
    $url = 'https://github.com/jrsoftware/issrc/releases/download/is-6_7_3/innosetup-6.7.3.exe'
    $sha256 = '9c73c3bae7ed48d44112a0f48e66742c00090bdb5bef71d9d3c056c66e97b732'
    Invoke-WebRequest -Uri $url -OutFile $setup
    if ((Get-FileHash -LiteralPath $setup -Algorithm SHA256).Hash -ne $sha256) {
        throw 'Unexpected SHA-256 for the Inno Setup compiler.'
    }

    $tools = Join-Path $work 'compiler'
    $argsForSetup = "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /SP- /CURRENTUSER /PORTABLE=1 /DIR=`"$tools`""
    $install = Start-Process -FilePath $setup -ArgumentList $argsForSetup -Wait -PassThru
    if ($install.ExitCode -ne 0) {
        throw "Inno Setup installation failed with exit code $($install.ExitCode)"
    }

    $staging = New-Item -ItemType Directory -Path (Join-Path $work 'installer')
    & (Join-Path $tools 'ISCC.exe') "/DAppVersion=$Version" "/DAmd64PayloadDir=$amd64" "/DArm64PayloadDir=$arm64" "/DCommonPayloadDir=$common" "/DOutputDir=$($staging.FullName)" $recipe
    if ($LASTEXITCODE -ne 0) {
        throw "Inno Setup compilation failed with exit code $LASTEXITCODE"
    }
    $output = New-Item -ItemType Directory -Force -Path $OutputDir
    $installer = Copy-Item -LiteralPath (Join-Path $staging.FullName "$name-setup.exe") -Destination $output.FullName -Force -PassThru
    Get-FileHash -LiteralPath $installer.FullName -Algorithm SHA256
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force
}
