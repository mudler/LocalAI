//go:build linux

// SPDX-License-Identifier: MIT
package xsysinfo

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The specs stand real character devices in for DRM render nodes:
// /dev/null is 1:3 and /dev/zero is 1:5 on every Linux system.
var _ = Describe("readAMDSysfsGPUMemory render node check", func() {
	var root, devDir string

	BeforeEach(func() {
		root = filepath.Join(GinkgoT().TempDir(), "class", "drm")
		Expect(os.MkdirAll(root, 0o755)).To(Succeed())
		devDir = filepath.Join(GinkgoT().TempDir(), "dri")
		Expect(os.MkdirAll(devDir, 0o755)).To(Succeed())
		origDev, origVulkan := devDRIPath, listVulkanDevices
		DeferCleanup(func() { devDRIPath, listVulkanDevices = origDev, origVulkan })
		devDRIPath = devDir
		listVulkanDevices = func() []vulkanDevice { return nil }
	})

	// card lays out an AMD card whose render node has the given sysfs
	// device number.
	card := func(name, bdf, renderNode, devNum, vram, gtt string) {
		writeSysfsCard(root, name, bdf, map[string]string{
			"vendor":              "0x1002\n",
			"product_name":        name + "\n",
			"mem_info_vram_total": vram + "\n",
			"mem_info_vram_used":  "0\n",
			"mem_info_gtt_total":  gtt + "\n",
			"mem_info_gtt_used":   "0\n",
		})
		nodeDir := filepath.Join(root, "..", "devices", "pci", bdf, "drm", renderNode)
		Expect(os.MkdirAll(nodeDir, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(nodeDir, "dev"), []byte(devNum+"\n"), 0o644)).To(Succeed())
	}

	passThrough := func(name, target string) {
		Expect(os.Symlink(target, filepath.Join(devDir, name))).To(Succeed())
	}

	names := func() []string {
		var out []string
		for _, g := range readAMDSysfsGPUMemory(root) {
			out = append(out, g.Name)
		}
		return out
	}

	It("reads the device number of a character device", func() {
		num, ok := charDeviceNumber("/dev/null")
		Expect(ok).To(BeTrue())
		Expect(num).To(Equal("1:3"))
		_, ok = charDeviceNumber(root)
		Expect(ok).To(BeFalse())
	})

	It("drops a card whose render node was not passed into the container", func() {
		// Two discrete cards passed through, the iGPU (with a large
		// GTT pool) left on the host, as in #13694.
		card("card1", "0000:03:00.0", "renderD128", "1:3", "25753026560", "34359738368")
		card("card2", "0000:0a:00.0", "renderD129", "1:5", "12868124672", "34359738368")
		card("card3", "0000:7c:00.0", "renderD130", "226:130", "536870912", "31903784960")
		passThrough("renderD128", "/dev/null")
		passThrough("renderD129", "/dev/zero")

		got := readAMDSysfsGPUMemory(root)
		Expect(got).To(HaveLen(2))
		Expect([]string{got[0].Name, got[1].Name}).To(Equal([]string{"card1", "card2"}))
		Expect(got[0].TotalVRAM + got[1].TotalVRAM).To(Equal(uint64(25753026560 + 12868124672)))
	})

	It("matches a renamed node by device number", func() {
		card("card3", "0000:7c:00.0", "renderD130", "1:5", "536870912", "31903784960")
		passThrough("renderD128", "/dev/zero")

		Expect(names()).To(Equal([]string{"card3"}))
	})

	It("ignores regular files that only carry a node name", func() {
		card("card1", "0000:03:00.0", "renderD128", "1:3", "25753026560", "0")
		Expect(os.WriteFile(filepath.Join(devDir, "renderD128"), nil, 0o644)).To(Succeed())

		Expect(names()).To(BeEmpty())
	})

	It("drops every card with a render node when /dev/dri is absent", func() {
		card("card1", "0000:03:00.0", "renderD128", "1:3", "25753026560", "0")
		devDRIPath = filepath.Join(devDir, "missing")

		Expect(names()).To(BeEmpty())
	})

	It("keeps a card whose sysfs entry lists no render node", func() {
		writeSysfsCard(root, "card0", "0000:c5:00.0", map[string]string{
			"vendor":              "0x1002\n",
			"product_name":        "card0\n",
			"mem_info_vram_total": "536870912\n",
		})

		Expect(names()).To(Equal([]string{"card0"}))
	})
})
