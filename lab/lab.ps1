#!/usr/bin/env pwsh
param(
    [Parameter(Position = 0)]
    [string]$Command = "help",
    [Parameter(Position = 1, ValueFromRemainingArguments = $true)]
    [string[]]$Rest = @()
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$LabDir = $PSScriptRoot
$RepoRoot = Split-Path -Parent $LabDir
$ComposeFile = Join-Path $LabDir "compose.yaml"
$PackagesJson = Join-Path $LabDir "packages.json"
$PackagesDir = Join-Path $LabDir "packages"
$EnvExample = Join-Path $LabDir ".env.example"
$EnvFile = Join-Path $LabDir ".env"
$TruthDir = Join-Path $LabDir "truth"

$Stands = @("j6-current", "j5-old", "j3-legacy", "j5-hardened", "soft404", "not-joomla")
$JoomlaStands = @("j6-current", "j5-old", "j3-legacy", "j5-hardened")
$StandPorts = @{
    "j6-current" = 8181
    "j5-old" = 8182
    "j3-legacy" = 8183
    "j5-hardened" = 8184
    "soft404" = 8185
    "not-joomla" = 8186
}
$StandDatabases = @{
    "j6-current" = "joomla_j6"
    "j5-old" = "joomla_j5"
    "j3-legacy" = "joomla_j3"
    "j5-hardened" = "joomla_j5h"
}
$StandPackages = @{
    "j6-current" = @(
        "plg_system_helixultimate_v2.2.11.zip",
        "helixultimate_template_v2.2.11.zip",
        "pkg_jce_299917.zip",
        "com_phocagallery_v6.1.10.zip",
        "pkg_kunena_v7.1.3_2026-12-21.zip",
        "astroid-framework-4.0.2.zip"
    )
    "j5-old" = @(
        "plg_system_helixultimate_v2.2.9.zip",
        "helixultimate_template_v2.2.9.zip",
        "pkg_jce_29994.zip",
        "com_phocagallery_v6.1.5.zip",
        "pkg_kunena_v6.4.21_2026-12-21.zip",
        "astroid-framework-3.6.2.zip"
    )
    "j3-legacy" = @()
    "j5-hardened" = @(
        "plg_system_helixultimate_v2.2.9.zip",
        "helixultimate_template_v2.2.9.zip",
        "pkg_jce_29994.zip",
        "com_phocagallery_v6.1.5.zip",
        "pkg_kunena_v6.4.21_2026-12-21.zip",
        "astroid-framework-3.6.2.zip"
    )
}

function Show-Usage {
    Write-Host @"
Usage: .\lab\lab.ps1 <command> [arguments]

Commands:
  fetch                    Download package ZIPs into lab/packages and verify SHA-256
  up <stand> [stand...]    Start MariaDB when needed and at most two stands
  down                     Stop and remove lab containers; named volumes are kept
  truth [stand...]         Read #__extensions from Joomla databases into lab/truth
  check [stand...]         Run Jextant against stands and compare core version with truth
  help                     Show this message

Stands: $($Stands -join ", ")
"@
}

function Initialize-Env {
    if (-not (Test-Path -LiteralPath $EnvFile)) {
        Copy-Item -LiteralPath $EnvExample -Destination $EnvFile
        Write-Host "created lab/.env from lab/.env.example (fake lab credentials)"
    }
}

function Get-EnvValue([string]$Name) {
    $escaped = [regex]::Escape($Name)
    $lines = @(Get-Content -LiteralPath $EnvFile | Where-Object { $_ -match "^\s*$escaped\s*=" })
    if ($lines.Count -eq 0) {
        throw "missing $Name in lab/.env"
    }
    $line = $lines[-1]
    $value = $line.Substring($line.IndexOf("=") + 1).Trim()
    if (($value.StartsWith('"') -and $value.EndsWith('"')) -or
        ($value.StartsWith("'") -and $value.EndsWith("'"))) {
        $value = $value.Substring(1, $value.Length - 2)
    }
    return $value
}

function Get-Packages {
    $packages = Get-Content -Raw -LiteralPath $PackagesJson | ConvertFrom-Json
    return @($packages)
}

function Get-PackageEntry([string]$Name) {
    foreach ($entry in (Get-Packages)) {
        if ($entry.name -eq $Name) {
            return $entry
        }
    }
    throw "unknown package: $Name"
}

function Get-FileSha256([string]$Path) {
    return (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash.ToLowerInvariant()
}

function Assert-PackagesPresent([string[]]$Names) {
    foreach ($name in @($Names)) {
        if ([string]::IsNullOrEmpty($name)) {
            continue
        }
        $entry = Get-PackageEntry $name
        $file = Join-Path $PackagesDir $name
        if (-not (Test-Path -LiteralPath $file)) {
            throw "missing package $name; run .\lab\lab.ps1 fetch"
        }
        if ((Get-FileSha256 $file) -ne $entry.sha256.ToLowerInvariant()) {
            throw "SHA-256 mismatch for $name; run fetch again"
        }
    }
}

function Invoke-Compose([string[]]$ComposeArgs) {
    & docker compose -f $ComposeFile --env-file $EnvFile @ComposeArgs
    if ($LASTEXITCODE -ne 0) {
        throw "docker compose failed: $($ComposeArgs -join ' ')"
    }
}

function Get-ComposeContainerId([string]$Service) {
    $id = & docker compose -f $ComposeFile --env-file $EnvFile ps -q $Service 2>$null
    if ($LASTEXITCODE -ne 0) {
        return ""
    }
    return [string]($id | Select-Object -First 1)
}

function Show-ContainerLogs([string]$Service, [int]$Lines = 100) {
    & docker compose -f $ComposeFile --env-file $EnvFile logs --tail $Lines $Service
}

function Wait-DbHealthy([int]$TimeoutSeconds = 120) {
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        $id = Get-ComposeContainerId "db"
        if (-not [string]::IsNullOrEmpty($id)) {
            $state = & docker inspect --format "{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}" $id 2>$null
            if ($LASTEXITCODE -eq 0 -and $state -eq "healthy") {
                return
            }
            if ($state -eq "exited" -or $state -eq "dead") {
                Show-ContainerLogs "db"
                throw "db container stopped during startup"
            }
        }
        Start-Sleep -Milliseconds 500
    }
    throw "db did not become healthy within $TimeoutSeconds seconds"
}

function Wait-ServiceReady([string]$Name, [int]$TimeoutSeconds = 600) {
    $url = "http://127.0.0.1:$($StandPorts[$Name])/"
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        $id = Get-ComposeContainerId $Name
        if (-not [string]::IsNullOrEmpty($id)) {
            $state = & docker inspect --format "{{.State.Status}}" $id 2>$null
            if ($state -eq "exited" -or $state -eq "dead") {
                Show-ContainerLogs $Name 160
                throw "$Name container stopped during startup ($state)"
            }
        }
        try {
            $resp = Invoke-WebRequest -Uri $url -TimeoutSec 5 -SkipHttpErrorCheck
            if ($resp.StatusCode -ge 200 -and $resp.StatusCode -lt 400) {
                return
            }
        } catch {
        }
        Start-Sleep -Milliseconds 1000
    }
    Show-ContainerLogs $Name 160
    throw "$Name did not answer at $url within $TimeoutSeconds seconds"
}

function Invoke-J3Post([string]$Url, [hashtable]$Fields, $Session, [ref]$Token) {
    $body = @{}
    foreach ($key in $Fields.Keys) {
        $body[$key] = $Fields[$key]
    }
    $body["format"] = "json"
    $body[$Token.Value] = "1"
    $resp = Invoke-WebRequest -Uri $Url -Method Post -Body $body -WebSession $Session -SkipHttpErrorCheck
    if ($resp.StatusCode -ge 400) {
        throw "Joomla 3 installer returned HTTP $($resp.StatusCode): $($resp.Content)"
    }
    $json = $resp.Content | ConvertFrom-Json
    if ($Token.Value -ne $null -and $json.PSObject.Properties["token"] -and -not [string]::IsNullOrEmpty($json.token)) {
        $Token.Value = [string]$json.token
    }
    return $json
}

function Install-Joomla3IfNeeded {
    & docker compose -f $ComposeFile --env-file $EnvFile exec -T j3-legacy sh -c "test -f /var/www/html/configuration.php" 2>$null
    if ($LASTEXITCODE -eq 0) {
        & docker compose -f $ComposeFile --env-file $EnvFile exec -T j3-legacy sh -c "rm -rf /var/www/html/installation" 2>$null
        return
    }

    Write-Host "installing  j3-legacy via the Joomla 3 web installer"
    $base = "http://127.0.0.1:$($StandPorts['j3-legacy'])/installation/index.php"
    $session = New-Object Microsoft.PowerShell.Commands.WebRequestSession
    $page = Invoke-WebRequest -Uri $base -WebSession $session
    $match = [regex]::Match($page.Content, 'name="([0-9a-f]{32})"')
    if (-not $match.Success) {
        throw "cannot find Joomla 3 installer token"
    }
    $token = $match.Groups[1].Value
    $dbPassword = Get-EnvValue "LAB_DB_ROOT_PASSWORD"
    $adminUser = Get-EnvValue "LAB_ADMIN_USER"
    $adminUsername = Get-EnvValue "LAB_ADMIN_USERNAME"
    $adminPassword = Get-EnvValue "LAB_ADMIN_PASSWORD"
    $adminEmail = Get-EnvValue "LAB_ADMIN_EMAIL"

    $null = Invoke-J3Post $base @{
        task = "site"
        "jform[language]" = "en-GB"
        "jform[site_name]" = "Jextant Lab j3-legacy"
        "jform[admin_email]" = $adminEmail
        "jform[admin_user]" = $adminUsername
        "jform[admin_password]" = $adminPassword
        "jform[admin_password2]" = $adminPassword
        "jform[site_offline]" = "0"
    } $session ([ref]$token)
    $null = Invoke-J3Post $base @{
        task = "database"
        "jform[db_type]" = "mysqli"
        "jform[db_host]" = "db"
        "jform[db_user]" = "root"
        "jform[db_pass]" = $dbPassword
        "jform[db_name]" = $StandDatabases["j3-legacy"]
        "jform[db_old]" = "remove"
        "jform[db_prefix]" = "joom_"
    } $session ([ref]$token)
    $null = Invoke-J3Post $base @{
        task = "summary"
        "jform[sample_file]" = ""
        "jform[summary_email]" = "0"
        "jform[summary_email_passwords]" = "0"
        "jform[db_type]" = "mysqli"
    } $session ([ref]$token)
    $null = Invoke-J3Post "$base`?task=InstallDatabase_remove" @{} $session ([ref]$token)
    $null = Invoke-J3Post "$base`?task=InstallDatabase" @{} $session ([ref]$token)
    $null = Invoke-J3Post "$base`?task=InstallConfig" @{} $session ([ref]$token)

    & docker compose -f $ComposeFile --env-file $EnvFile exec -T j3-legacy sh -c "rm -rf /var/www/html/installation"
    if ($LASTEXITCODE -ne 0) {
        throw "failed to remove the Joomla 3 installation folder"
    }
}

function Invoke-Fetch {
    New-Item -ItemType Directory -Force -Path $PackagesDir | Out-Null
    $oldProgress = $ProgressPreference
    $ProgressPreference = "SilentlyContinue"
    try {
        foreach ($entry in (Get-Packages)) {
            $target = Join-Path $PackagesDir $entry.name
            $expected = $entry.sha256.ToLowerInvariant()
            if (Test-Path -LiteralPath $target) {
                if ((Get-FileSha256 $target) -eq $expected) {
                    Write-Host "cached    $($entry.name) $($entry.version)"
                    continue
                }
                Remove-Item -LiteralPath $target -Force
            }
            $tmp = "$target.part"
            if (Test-Path -LiteralPath $tmp) {
                Remove-Item -LiteralPath $tmp -Force
            }
            Write-Host "download  $($entry.name) $($entry.version)"
            try {
                Invoke-WebRequest -Uri $entry.url -OutFile $tmp -TimeoutSec 300
            } catch {
                if (Test-Path -LiteralPath $tmp) {
                    Remove-Item -LiteralPath $tmp -Force
                }
                throw
            }
            $actual = Get-FileSha256 $tmp
            if ($actual -ne $expected) {
                Remove-Item -LiteralPath $tmp -Force
                throw "SHA-256 mismatch for $($entry.name): got $actual, want $expected"
            }
            Move-Item -LiteralPath $tmp -Destination $target -Force
            Write-Host "verified  $($entry.name)"
        }
    } finally {
        $ProgressPreference = $oldProgress
    }
}

function Invoke-Up {
    param([string[]]$Names)

    $Names = @($Names | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if ($Names.Count -eq 0) {
        throw "usage: .\lab\lab.ps1 up <stand> [stand...]"
    }
    foreach ($name in $Names) {
        if ($Stands -notcontains $name) {
            throw "unknown stand: $name"
        }
    }
    if ($Names.Count -gt 2) {
        throw "start at most two stands at a time because Docker has 4 GB"
    }

    Initialize-Env
    $needsDb = $false
    $packageNames = @()
    foreach ($name in $Names) {
        if ($JoomlaStands -contains $name) {
            $needsDb = $true
        }
        if ($StandPackages.ContainsKey($name)) {
            $packageNames += $StandPackages[$name]
        }
    }
    if ($packageNames.Count -gt 0) {
        Assert-PackagesPresent $packageNames
    }
    if ($needsDb) {
        Write-Host "starting db"
        Invoke-Compose @("up", "-d", "db")
        Wait-DbHealthy
    }

    Write-Host "starting $($Names -join ', ')"
    Invoke-Compose (@("up", "-d") + $Names)
    foreach ($name in $Names) {
        Wait-ServiceReady $name
        if ($name -eq "j3-legacy") {
            Install-Joomla3IfNeeded
        }
        Write-Host "ready     $name http://127.0.0.1:$($StandPorts[$name])/"
    }
}

function Invoke-Down {
    Initialize-Env
    Invoke-Compose @("down")
    Write-Host "stopped lab containers; named volumes are kept"
}

function ConvertFrom-HexString([string]$Hex) {
    if ([string]::IsNullOrEmpty($Hex) -or $Hex -eq "NULL") {
        return ""
    }
    $bytes = [byte[]]::new($Hex.Length / 2)
    for ($i = 0; $i -lt $bytes.Length; $i++) {
        $bytes[$i] = [Convert]::ToByte($Hex.Substring($i * 2, 2), 16)
    }
    return [Text.Encoding]::UTF8.GetString($bytes)
}

function Get-JsonField($Object, [string]$Name) {
    if ($null -eq $Object) {
        return ""
    }
    $property = $Object.PSObject.Properties[$Name]
    if ($null -eq $property -or $null -eq $property.Value) {
        return ""
    }
    return [string]$property.Value
}

function Invoke-Truth {
    param([string[]]$Names)

    Initialize-Env
    $Names = @($Names | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if ($Names.Count -eq 0) {
        $Names = $JoomlaStands
    }
    foreach ($name in $Names) {
        if ($JoomlaStands -notcontains $name) {
            throw "truth supports only: $($JoomlaStands -join ', ')"
        }
    }

    Invoke-Compose @("up", "-d", "db")
    Wait-DbHealthy
    New-Item -ItemType Directory -Force -Path $TruthDir | Out-Null
    $dbPassword = Get-EnvValue "LAB_DB_ROOT_PASSWORD"

    foreach ($name in $Names) {
        $dbName = $StandDatabases[$name]
        $sql = "SELECT HEX(type), HEX(element), HEX(folder), client_id, enabled, HEX(manifest_cache) FROM $dbName.joom_extensions ORDER BY type, element, folder, client_id, extension_id;"
        $rows = & docker compose -f $ComposeFile --env-file $EnvFile exec -T -e "MYSQL_PWD=$dbPassword" db mariadb -uroot -N -B -e $sql
        if ($LASTEXITCODE -ne 0) {
            throw "cannot query database $dbName for $name"
        }
        if ($null -eq $rows) {
            $rows = @()
        } else {
            $rows = @($rows)
        }

        $extensions = [System.Collections.Generic.List[object]]::new()
        $coreVersion = ""
        foreach ($row in $rows) {
            $fields = @($row -split "`t")
            if ($fields.Count -lt 6) {
                throw "unexpected database row for ${name}: $row"
            }
            $type = ConvertFrom-HexString $fields[0]
            $element = ConvertFrom-HexString $fields[1]
            $folder = ConvertFrom-HexString $fields[2]
            $clientId = [int]$fields[3]
            $enabled = [int]$fields[4]
            $manifestJson = ConvertFrom-HexString $fields[5]
            $cache = $null
            if (-not [string]::IsNullOrEmpty($manifestJson)) {
                try {
                    $cache = $manifestJson | ConvertFrom-Json
                } catch {
                    $cache = $null
                }
            }
            $extName = Get-JsonField $cache "name"
            $version = Get-JsonField $cache "version"
            $client = switch ($clientId) {
                0 { "site" }
                1 { "administrator" }
                default { "client-$clientId" }
            }
            $extensions.Add([ordered]@{
                type = $type
                element = $element
                folder = $folder
                client_id = $clientId
                client = $client
                enabled = $enabled
                name = $extName
                version = $version
            })
            if ($type -eq "file" -and ($element -eq "files_joomla" -or $extName -eq "files_joomla")) {
                $coreVersion = $version
            }
        }
        if ([string]::IsNullOrEmpty($coreVersion)) {
            throw "core version not found in $dbName.joom_extensions for $name"
        }

        $truth = [ordered]@{
            stand = $name
            core_version = $coreVersion
            extensions = @($extensions)
        }
        $path = Join-Path $TruthDir "$name.json"
        $json = ($truth | ConvertTo-Json -Depth 8) + "`n"
        [IO.File]::WriteAllText($path, $json, [Text.UTF8Encoding]::new($false))
        Write-Host "wrote     lab/truth/$name.json ($($extensions.Count) extensions, core $coreVersion)"
    }
}

function Invoke-Check {
    param([string[]]$Names)

    Initialize-Env
    $Names = @($Names | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if ($Names.Count -eq 0) {
        $Names = $Stands
    }
    foreach ($name in $Names) {
        if ($Stands -notcontains $name) {
            throw "unknown stand: $name"
        }
    }

    $binary = Join-Path $RepoRoot "bin\jextant.exe"
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $binary) | Out-Null
    Push-Location $RepoRoot
    try {
        & go build -o $binary ./cmd/jextant
        if ($LASTEXITCODE -ne 0) {
            throw "go build failed"
        }
    } finally {
        Pop-Location
    }

    $failures = [System.Collections.Generic.List[string]]::new()
    foreach ($name in $Names) {
        $url = "http://127.0.0.1:$($StandPorts[$name])/"
        $truth = $null
        $truthPath = Join-Path $TruthDir "$name.json"
        if ($JoomlaStands -contains $name) {
            if (-not (Test-Path -LiteralPath $truthPath)) {
                $message = "$name`: missing truth file; run .\lab\lab.ps1 truth"
                Write-Host "FAIL      $message"
                $failures.Add($message)
                continue
            }
            $truth = Get-Content -Raw -LiteralPath $truthPath | ConvertFrom-Json
        }

        $scanOutput = & $binary scan --rate 100 $url 2>&1
        $exitCode = $LASTEXITCODE
        $text = ($scanOutput | Out-String)
        $status = ""
        $versionStatus = ""
        $versionDetail = ""
        foreach ($line in ($text -split "`r?`n")) {
            if ($line -match "^Status\s+(\S+)") {
                $status = $Matches[1]
            } elseif ($line -match "^Version\s+(\S+)(?:\s+(.*))?$") {
                $versionStatus = $Matches[1]
                if ($Matches.ContainsKey(2)) {
                    $versionDetail = $Matches[2].Trim()
                }
            }
        }

        $problems = [System.Collections.Generic.List[string]]::new()
        if ($name -eq "soft404" -or $name -eq "not-joomla") {
            if ($exitCode -ne 3) {
                $problems.Add("exit code $exitCode, want 3")
            }
            if ($status -ne "not_joomla") {
                $problems.Add("status '$status', want 'not_joomla'")
            }
        } else {
            if ($exitCode -ne 0) {
                $problems.Add("exit code $exitCode, want 0")
            }
            if ($status -ne "ok") {
                $problems.Add("status '$status', want 'ok'")
            }
            if ($name -eq "j5-hardened") {
                if ($versionStatus -ne "unknown" -or $versionDetail -ne "blocked") {
                    $problems.Add("version '$versionStatus $versionDetail', want 'unknown blocked'")
                }
            } else {
                $want = [string]$truth.core_version
                if ($versionStatus -ne "exact" -or $versionDetail -ne $want) {
                    $problems.Add("version '$versionStatus $versionDetail', want 'exact $want'")
                }
            }
        }

        if ($problems.Count -eq 0) {
            Write-Host "PASS      $name"
        } else {
            Write-Host "FAIL      $name`: $($problems -join '; ')"
            Write-Host $text.TrimEnd()
            $failures.Add($name)
        }
    }

    if ($failures.Count -gt 0) {
        throw "check failed for: $($failures -join ', ')"
    }
    Write-Host "check passed for: $($Names -join ', ')"
}

switch ($Command.ToLowerInvariant()) {
    "fetch" { Invoke-Fetch }
    "up" { Invoke-Up -Names @($Rest) }
    "down" { Invoke-Down }
    "truth" { Invoke-Truth -Names @($Rest) }
    "check" { Invoke-Check -Names @($Rest) }
    "help" { Show-Usage }
    default {
        Show-Usage
        throw "unknown command: $Command"
    }
}
