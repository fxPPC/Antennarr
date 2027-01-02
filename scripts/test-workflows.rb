# Exercise the actual required check with synthetic GitHub job results.
require 'open3'
require 'yaml'
require 'tmpdir'

def jobs(file)
  path = File.expand_path("../.github/workflows/#{file}.yml", __dir__)
  YAML.safe_load(File.read(path), aliases: true).fetch('jobs')
end

source = jobs('source-checks')
gate = source.fetch('test')
abort 'Required status check renamed' unless gate.fetch('name') == 'Source and media tests'
abort 'Missing CI dependency' unless gate.fetch('needs').sort == %w[docs images native upgrades]
step = gate.fetch('steps').last

def exercise(step, event, release, docs, only, expected)
  variables = %w[NATIVE_RESULT UPGRADES_RESULT IMAGES_RESULT]
  env = { 'EVENT' => event, 'RELEASE' => release.to_s, 'DOCS_RESULT' => docs, 'DOCS_ONLY' => only }
  env.update(variables.zip(expected).to_h)
  abort 'Check the status variables' unless env.keys.sort == step.fetch('env').keys.sort
  cases = [env]
  variables.each do |key|
    %w[success skipped failure cancelled].each { |result| cases << env.merge(key => result) }
  end
  cases.uniq.each do |values|
    output, status = Open3.capture2e(values, 'bash', '-e', '-c', step.fetch('run'))
    should_pass = values == env && !%w[failure cancelled].include?(docs)
    abort "Unexpected result for #{values.inspect}: #{output}" unless status.success? == should_pass
  end
end

exercise(step, 'pull_request', false, 'success', 'true', %w[skipped skipped skipped])
exercise(step, 'pull_request', false, 'success', 'false', %w[success success success])
exercise(step, 'push', false, 'failure', '', %w[success success success])
exercise(step, 'push', false, 'cancelled', '', %w[skipped skipped skipped])
exercise(step, 'workflow_dispatch', false, 'skipped', '', %w[success success success])
exercise(step, 'workflow_dispatch', true, 'skipped', '', %w[success success skipped])

release = jobs('release')
publish = release.fetch('publish')
abort 'Missing release approval' unless publish.fetch('environment') == 'release'
%w[preflight verify-source candidate native-apps].each do |job|
  abort "Missing publication gate for #{job}" unless publish.fetch('needs').include?(job) &&
    publish.fetch('if').include?("needs.#{job}.result == 'success'")
end
abort 'Missing native installer condition' unless publish.fetch('if').include?("needs.preflight.outputs.native_apps == 'false'")
puts 'Passed documentation, full, manual, and release gate checks.'

# Fail before writing registry tags if an installer or Linux archive is
# missing, or if a download from a different version was transferred.
linux_condition = "needs.preflight.outputs.linux_binaries == 'true'"
linux_build = release.fetch('candidate').fetch('steps').find { |s| s['name'] == 'Package the tested standalone Linux binary' }
linux_gate = publish.fetch('steps').find { |s| s['name'] == 'Verify the two tested Linux downloads' }
desktop_gate = publish.fetch('steps').find { |s| s['name'] == 'Verify the two tested universal downloads' }
abort 'Incorrect Linux packaging policy' unless linux_build.fetch('if') == linux_condition &&
  linux_gate.fetch('if') == linux_condition &&
  release.dig('preflight', 'outputs', 'linux_binaries') == '${{ steps.version.outputs.linux_binaries }}'
%w[v1.4.0-beta.1 v1.4.0-beta.2 v1.4.0-beta.3 v1.4.0-beta.4 v1.4.0-beta.5 v1.4.0].each do |version|
  [[linux_gate, %w[linux-amd64.tar.gz linux-arm64.tar.gz]],
   [desktop_gate, %w[macos-universal.dmg windows-universal-setup.exe]]].each do |gate, files|
    Dir.mktmpdir do |dir|
      Dir.mkdir(File.join(dir, 'release'))
      paths = files.map { |file| File.join(dir, 'release', "antennarr-#{version}-#{file}") }
      run = lambda do |expected|
        output, status = Open3.capture2e({ 'VERSION' => version }, 'bash', '-e', '-c', gate.fetch('run'), chdir: dir)
        abort "Unexpected #{version} asset check for #{files.inspect}: #{output}" unless status.success? == expected
      end
      File.write(paths.first, 'tested')
      run.call(false)
      File.write(paths.last, 'tested')
      run.call(true)
      File.rename(paths.last, paths.last.sub(version, 'v1.3.3'))
      run.call(false)
    end
  end
end
puts 'Passed Linux and desktop download checks for 1.4 beta and stable.'

desktop = jobs('native-downloads')
%w[macos windows].each do |platform|
  pr = desktop.fetch("smoke-#{platform}").dig('strategy', 'matrix', 'include')
  extra = desktop.fetch("release-#{platform}").dig('strategy', 'matrix', 'include')
  abort "Missing 1.3.3 coverage on #{platform}" unless %w[amd64 arm64].all? do |arch|
    pr.any? { |row| row['target'] == "#{platform}-#{arch}" && row['baseline'] == 'v1.3.3' }
  end
  abort 'Keep 1.2 checks release-only' if pr.any? { |row| row['baseline'].start_with?('v1.2.') }
  abort 'Expected one 1.2.4 upgrade per OS' unless extra.count { |row| row['baseline'] == 'v1.2.4' } == 1
  (pr + extra).each do |row|
    version = row.fetch('baseline')
    abort "Unexpected desktop baseline #{version}" unless version.empty? || version.match?(/^v1\.[23]\.\d+$/)
  end
end
puts 'Passed desktop release line checks.'
