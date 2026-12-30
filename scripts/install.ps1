# Installs rexy on Windows, or replaces an older one:
#
#   irm https://github.com/AwaludinAR/Rexy/releases/latest/download/install.ps1 | iex
#
# REXY_VERSION picks a version other than the latest, such as 0.3.0.
# REXY_INSTALL_DIR picks the directory. The default is
# %LOCALAPPDATA%\Programs\rexy.

# iex runs this in the user's own session, so the settings must stay in a scope.
& {
    $ErrorActionPreference = 'Stop'
    # The progress bar makes downloads many times slower in Windows PowerShell.
    $ProgressPreference = 'SilentlyContinue'
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $releases = 'https://github.com/AwaludinAR/Rexy/releases'

    # An emulated PowerShell sees its own architecture in the first variable.
    $machine = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    $arch = switch ($machine) {
        'AMD64' { 'amd64' }
        'ARM64' { 'arm64' }
        default { throw "rexy: there is no build for $machine" }
    }
    $dir = if ($env:REXY_INSTALL_DIR) { $env:REXY_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\rexy' }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ([Guid]::NewGuid())
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        $from = if ($env:REXY_VERSION) { "download/v$($env:REXY_VERSION -replace '^v')" } else { 'latest/download' }
        $sums = Join-Path $tmp 'checksums.txt'
        Invoke-WebRequest -UseBasicParsing "$releases/$from/checksums.txt" -OutFile $sums
        $line = Select-String -Path $sums -Pattern "^([0-9a-f]{64})  (rexy_([0-9.]+)_windows_$arch\.zip)$" | Select-Object -First 1
        if (-not $line) { throw "rexy: this release has no build for windows/$arch" }
        $want, $archive, $version = $line.Matches[0].Groups[1..3].Value

        Write-Host "downloading rexy $version for windows/$arch"
        $zip = Join-Path $tmp $archive
        Invoke-WebRequest -UseBasicParsing "$releases/download/v$version/$archive" -OutFile $zip
        if ((Get-FileHash $zip -Algorithm SHA256).Hash -ne $want) {
            throw 'rexy: the download does not match its checksum; try again'
        }
        Expand-Archive $zip -DestinationPath $tmp

        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $target = Join-Path $dir 'rexy.exe'
        $old = Join-Path $dir '.rexy.exe.old'
        $new = Join-Path $dir '.rexy.exe.new'
        Copy-Item (Join-Path $tmp 'rexy.exe') $new -Force
        # Windows can rename a running program but not overwrite it.
        if (Test-Path $target) {
            Remove-Item $old -Force -ErrorAction SilentlyContinue
            Move-Item $target $old -Force
        }
        Move-Item $new $target
        Remove-Item $old -Force -ErrorAction SilentlyContinue
        Write-Host "installed $target"
    } finally {
        Remove-Item $tmp -Recurse -Force
    }

    # The registry keeps entries such as %USERPROFILE%\bin, which
    # GetEnvironmentVariable would expand for good.
    $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
    $userPath = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    if (($userPath -split ';') -notcontains $dir) {
        $key.SetValue('Path', "$userPath;$dir".Trim(';'), 'ExpandString')
        # Any change through this call tells running programs to read the PATH again.
        [Environment]::SetEnvironmentVariable('REXY_INSTALLER', $null, 'User')
        $env:Path += ";$dir"
        Write-Host "added $dir to your PATH; terminals that are already open need a restart"
    }
    $key.Close()
    Write-Host 'next: rexy provider add'
}
