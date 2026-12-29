-- Install everything Neovim would otherwise fetch when it first starts in a VM:
-- the plugins at their locked versions, Mason's tools and language servers, and
-- the Tree-sitter parsers. For a config that uses lazy.nvim; any other is left
-- be. What cannot be installed is named, and does not stop the build.
local function say(...)
  io.stdout:write("\nnvim: ", table.concat({ ... }, " "), "\n")
end

local function finish()
  vim.cmd("qall!")
end

local has_lazy, lazy = pcall(require, "lazy")
if not has_lazy then
  say("no lazy.nvim in this config, nothing to install")
  return finish()
end
local plugins = require("lazy.core.config").plugins
local function opts(name)
  return plugins[name] and require("lazy.core.plugin").values(plugins[name], "opts", false) or {}
end

lazy.restore({ wait = true, show = false })
lazy.load({ plugins = vim.tbl_keys(plugins) })

local has_mason, registry = pcall(require, "mason-registry")
if has_mason then
  -- Wait until nothing has been installing for five seconds, but not longer
  -- than ten minutes.
  local function settle()
    local quiet = 0
    vim.wait(600000, function()
      local busy = vim.iter(registry.get_all_packages()):any(function(p)
        return p:is_installing()
      end)
      quiet = busy and 0 or quiet + 1
      return quiet >= 10
    end, 500)
  end
  settle() -- loading the plugins has started some installs

  local wanted = vim.list_slice(opts("mason.nvim").ensure_installed or {})
  -- mason-lspconfig installs language servers only when there is a screen.
  local has_servers, settings = pcall(require, "mason-lspconfig.settings")
  if has_servers then
    local packages = require("mason-lspconfig").get_mappings().lspconfig_to_package
    for _, server in ipairs(settings.current.ensure_installed) do
      wanted[#wanted + 1] = packages[server]
    end
  end
  for _, name in ipairs(wanted) do
    local found, package = pcall(registry.get_package, name)
    if found and not package:is_installed() and not package:is_installing() then
      pcall(package.install, package)
    end
  end
  settle()
  local missing = vim.iter(wanted):filter(function(name)
    return not registry.is_installed(name)
  end):totable()
  say(#registry.get_installed_packages(), "tools and language servers are installed")
  if #missing > 0 then
    say("these could not be installed:", table.concat(missing, " "))
  end
end

local parsers = opts("nvim-treesitter").ensure_installed
if type(parsers) == "table" then
  local ok, err = pcall(function()
    require("nvim-treesitter").install(parsers):wait(300000)
  end)
  if not ok then
    say("the Tree-sitter parsers could not be installed:", tostring(err))
  end
  say(#vim.fn.glob(vim.fn.stdpath("data") .. "/site/parser/*.so", true, true), "parsers are installed")
end
finish()
