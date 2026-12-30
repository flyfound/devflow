package main

// build.go —— 研发循环编排（实现→确定性验证→根因回传→测试→确定性验证）
// 盲测教训编码：
// - 实现/测试拆两次调用（防 4095 输出截断），同一角色传递代码上下文
// - 机械错误先确定性自愈（gofmt/未用 import），烧不起模型轮次
// - 失败必须结构化回传（完整报错+规格依据），不打地鼠

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const devDir = "02-研发"

func cmdBuild(dir string) error {
	state, err := loadState(dir)
	if err != nil {
		return err
	}
	if state.FrozenBaseline == "" {
		return fmt.Errorf("基线未冻结：先 devflow design + devflow approve")
	}
	cfg := loadConfig(dir)
	// V1.9.2：档位横幅——b2c-admin 二次教训：doctor 与 build 可能跑在不同目录/不同 json 上，
	// 档位必须在 build 现场明示；stdlib 档给出醒目警告
	switch cfg.Framework {
	case "goframe":
		fmt.Println("▶ 框架档：goframe——产物必须含 internal/ 分层（api/controller/service/logic/dao/model）与 CDN 版前端")
	case "goframe-vite":
		fmt.Println("▶ 框架档：goframe-vite——产物必须含 internal/ 分层、web/ Vite 工程（npm 构建）")
	default:
		fmt.Println("▶ 框架档：stdlib——单包平铺，无分层无前端 ⚠️⚠️")
		fmt.Println("   若你期望架构设计/连库/前端：本目录 devflow.json 没配 framework（doctor 只检查你传入的目录！）")
	}
	client, err := NewLLMClient(cfg.Model, cfg.MaxTokens)
	if err != nil {
		return err
	}
	spec := mustRead(filepath.Join(dir, state.FrozenBaseline))
	// V1.7.6：重跑先归档旧账——报告只算本轮，历史轮次进 HistoryCalls（上午实测混账教训）
	archiveLedger(state)
	target := filepath.Join(dir, devDir)
	if err := osMkdirAll(target); err != nil {
		return err
	}

	// ===== 阶段一：实现循环 =====
	implRound := 0
	implSys, implFixSys, testSys := frameworkSystems(cfg)
	system, user := implSys, spec
	for {
		implRound++
		var result ChatResult
		var batched bool
		var files []ExtractedFile
		var xerr error
		fmt.Printf("▶ 研发·实现（第 %d 轮）...\n", implRound)
		// R16：首轮分两批输出——50+ 文件单次响应在续写耗尽后仍截断（R13-R15 三轮实锤，
		// 每轮截断点不同→失败形态轮换）。按层拆两批，每批独立调用各自享受续写
		if implRound == 1 {
			batches := implBatchScopes(cfg)
			for bi, scope := range batches {
				fmt.Printf("  📦 批次 %d/%d：%s\n", bi+1, len(batches), batchTitle(bi))
				bResult, bErr := client.Chat(implSys, spec+"\n\n"+scope)
				if bErr != nil {
					return fmt.Errorf("实现批次 %d 调用失败: %w", bi+1, bErr)
				}
				recordCall(state, implStageName(1), implRound, bResult)
				if w := truncateWarning(bResult, "实现批次"+itoa(bi+1), cfg.MaxTokens); w != "" {
					fmt.Println(w)
				}
				bFiles, bXerr := ExtractFiles(bResult.Content, target)
				if bXerr != nil {
					return fmt.Errorf("实现批次 %d 提取失败（本轮终止，应人工介入）: %w", bi+1, bXerr)
				}
				if err := WriteExtracted(bFiles, target); err != nil {
					return err
				}
				fmt.Printf("  📥 批次 %d 落盘 %d 个文件\n", bi+1, len(bFiles))
			}
			// 两批齐——批次模式跳过本轮 Chat/Extract/Write，直接走共享验证
			batched = true
			files = nil
		} else {
			var err error
			result, err = client.Chat(system, user)
			if err != nil {
				return fmt.Errorf("实现调用失败: %w", err)
			}
			recordCall(state, implStageName(implRound), implRound, result)
			if w := truncateWarning(result, "实现", cfg.MaxTokens); w != "" {
				fmt.Println(w)
			}
			files, xerr = ExtractFiles(result.Content, target)
			if xerr != nil {
				fmt.Printf("  ⚠️ 提取失败: %v\n", xerr)
				// R15：impl 响应被截断（续写耗尽仍 length）——把事实附进修复轮材料，
				// 模型知道上轮输出不完整，优先补缺失文件而不是纠结已有代码的报错
				if result.FinishReason == "length" {
					xerr = fmt.Errorf("%w（且上轮响应被 max_tokens 截断——输出可能整体缺失文件）", xerr)
				}
				if implRound >= cfg.MaxImplRounds {
					return fmt.Errorf("实现轮次耗尽仍无法提取文件，请人工查看 %s", devDir)
				}
				user = spec + "\n\n" + fmt.Sprintf(rootCauseTpl, "输出格式错误，无法提取文件: "+xerr.Error())
				user = appendHumanNotes(dir, user)
				system = implFixSys
				continue
			}
		} // else（修复轮 Chat 路径）
		if !batched {
			// R7：先执行模型标记的删除
			ApplyDeletesGuarded(target, ExtractDeletes(result.Content, target), files)
			if err := WriteExtracted(files, target); err != nil {
				return err
			}
		}
		// V1.9.1：go.mod 由流水线生成/接管——b2c-admin 实测模型写 go 1.21 而
		// 代码用 go1.23 语法（range-over-func），版本声明与语法不匹配直接编译死
		ensureGoMod(target, cfg)
		writeProjectConfig(target, cfg)

		// 确定性验证：build + vet（机械自愈在内部）
		res := RunBuildVet(target)
		if res.Passed {
			fmt.Printf("  ✅ build + vet 通过（自动修复: gofmt=%v 未用import=%v）\n", res.GoFmtFixed, res.ImportFixed)
			break
		}
		fmt.Printf("  ❌ build/vet 未通过\n")
		// V1.4 外科手术：带行号的编译/格式错误先窗口局部修补（不消耗研发轮次，最多两轮）
		surgicalPass := false
		for s := 0; s < 2 && !surgicalPass; s++ {
			passed, newOut := SurgicalPatch(target, client, res.Output)
			if passed {
				surgicalPass = true
				fmt.Printf("  ✅ build + vet 通过（第 %d 次局部修补后，未消耗研发轮次）\n", s+1)
			} else if newOut == res.Output {
				break // 无进展（无行号错误或修补未返回片段），升级全量修复
			} else {
				res.Output = newOut
			}
		}
		if surgicalPass {
			break
		}
		// R15：impl 响应被截断（续写耗尽仍 length）——把事实附进修复轮材料，
		// 模型知道上轮输出不完整，优先补缺失文件而不是纠结已有代码的报错
		if result.FinishReason == "length" {
			res.Output += "\n\n【上轮响应被 max_tokens 截断】你上轮的输出不完整（可能有文件整体缺失或尾部损坏）。若下方缺失包清单非空，优先为缺失包输出完整文件；所有输出文件保持完整闭合的代码围栏。"
		}
		if implRound >= cfg.MaxImplRounds {
			osWriteFile(filepath.Join(dir, "03-验证", "构建失败现场.md"), []byte(res.Output), 0o644)
			return fmt.Errorf("实现轮次耗尽（%d）仍未通过构建；失败现场已存 03-验证/构建失败现场.md——此时应人工介入而非继续烧模型", cfg.MaxImplRounds)
		}
		// R16：缺失符号清单——undefined: X 的符号附进材料（缺包清单抓不到包内符号缺失）
		if syms := extractMissingSymbols(res.Output); len(syms) > 0 {
			fmt.Printf("  🔍 缺失符号清单（%d 个）: %s\n", len(syms), strings.Join(syms, ", "))
			res.Output += "\n\n【缺失符号清单（带包前缀的 = 该包内缺此定义，直接在对应包补定义：model.Xxx 补进 internal/model、dao.Xxx 补进 internal/dao、service.Xxx 补进 internal/service；无前缀的检查其应在的辅助文件是否输出，controller 公共辅助应在 internal/controller/ctlkit/）】\n" + strings.Join(prefixLines(syms, "- "), "\n")
		}
		// R20：接缝错位定性——"imports must appear before other declarations" = 续写接错内容，
		// 修复轮必须整文件重输出（不是局部修补）
		if seams := detectSeamCorruption(res.Output); len(seams) > 0 {
			fmt.Printf("  🧵 接缝错位文件（%d 个）: %s\n", len(seams), strings.Join(seams, ", "))
			res.Output += "\n\n【接缝错位文件（以下文件因截断续写接错内容而损坏——文件中段出现了 import 块。修复方式：整文件重新完整输出，单一 import 块在文件头部、函数完整闭合；禁止局部修补）】\n" + strings.Join(prefixLines(seams, "- "), "\n")
		}
		// R22：同包重复声明——修复轮重输出分表文件后旧文件未删（DELETE 协议模型没主动用），
		// 机械删除有反删风险（操典钉的是按表拆分，包名同名文件未必是保留对象），交修复轮判断
		if rds := detectRedeclared(res.Output); len(rds) > 0 {
			fmt.Printf("  🔁 重复声明（%d 处）\n", len(rds))
			res.Output += "\n\n【同包同名符号重复声明（以下文件与另一文件声明了相同符号）】\n保留更符合操典 6.1 结构（dao 按表拆分）的版本，把保留文件缺的符号合并进去，多余文件用 === DELETE: 路径 === 标记删除；涉及：\n" + strings.Join(prefixLines(rds, "- "), "\n")
		}
		// R13：确定性缺包清单——is not in std 报错的项目内包附进材料，修复轮必须逐包补齐
		if missing := extractMissingPackages(res.Output, goModulePath(target)); len(missing) > 0 {
			// R19：分类处置——父包已是叶子包的 = 引用路径写错（修 import，禁止建错包）；
			// 其余 = 真缺包（补完整文件）。统一指令会误导模型创建 dao/account 这类错误子包
			refErrs, trueMissing := classifyMissingPackages(target, missing)
			if len(refErrs) > 0 {
				fmt.Printf("  🔀 引用路径错误（%d 个）: %s\n", len(refErrs), strings.Join(refErrs, ", "))
				res.Output += "\n\n【引用路径错误（GoFrame 教程结构偏差——以下包被 import 但不存在，其父包已是单包实现）】本项目的冻结操典采用单包简化结构：model/dao 都是单包，GoFrame 官方教程的 entity/do/dao 子包三件套不适用。修复方式：修改引用方——删除对子包的 import，改用单包路径（internal/model 或 internal/dao）；若单包内缺被引用的类型定义，在单包内直接补定义；禁止创建任何子包。涉及：\n" + strings.Join(prefixLines(refErrs, "- "), "\n")
			}
			if len(trueMissing) > 0 {
				fmt.Printf("  📦 确定性缺包清单（%d 个）: %s\n", len(trueMissing), strings.Join(trueMissing, ", "))
				res.Output += "\n\n【缺失包清单（上轮输出半套，必须为以下每个包补齐完整 .go 文件）】\n" + strings.Join(prefixLines(trueMissing, "- "), "\n")
			}
		}
		user = spec + "\n\n【你当前的实现】\n" + snapshotCode(target) + "\n\n" + fmt.Sprintf(rootCauseTpl, res.Output)
		user = appendHumanNotes(dir, user)
		system = implFixSys
	}

	// ===== 阶段二：测试循环 =====
	testRound := 0
	aList := specANumbers(spec)  // V1.6：A 标准覆盖度确定性门槛
	failHist := map[string]int{} // V1.7.2：测试名→连续失败轮数（跨轮累积，防盲改打转）
	system, user = testSys, spec+"\n\n【你已完成的实现】\n"+snapshotCode(target)
	for {
		testRound++
		fmt.Printf("▶ 研发·测试（第 %d 轮）...\n", testRound)
		var tBatched bool
		var result ChatResult
		var files []ExtractedFile
		var xerr error
		// R18：test 首轮分两批——30+ 测试文件单次响应半套（现场实锤：38 个 A 缺口只出 1 个测试文件）
		if testRound == 1 {
			batches := testBatchScopes(cfg)
			for bi, scope := range batches {
				fmt.Printf("  🧪 测试批次 %d/%d\n", bi+1, len(batches))
				bResult, bErr := client.Chat(testSys, spec+"\n\n"+scope)
				if bErr != nil {
					return fmt.Errorf("测试批次 %d 调用失败: %w", bi+1, bErr)
				}
				recordCall(state, testStageName(1), testRound, bResult)
				if w := truncateWarning(bResult, "测试批次"+itoa(bi+1), cfg.MaxTokens); w != "" {
					fmt.Println(w)
				}
				bFiles, bXerr := ExtractFiles(bResult.Content, target)
				if bXerr != nil {
					return fmt.Errorf("测试批次 %d 提取失败（本轮终止，应人工介入）: %w", bi+1, bXerr)
				}
				if err := WriteExtracted(bFiles, target); err != nil {
					return err
				}
				fmt.Printf("  📥 测试批次 %d 落盘 %d 个测试文件\n", bi+1, len(bFiles))
			}
			tBatched = true
			files = nil
		} else {
			var err error
			result, err = client.Chat(system, user)
			if err != nil {
				return fmt.Errorf("测试调用失败: %w", err)
			}
			recordCall(state, testStageName(testRound), testRound, result)
			files, xerr = ExtractFiles(result.Content, target)
		}

		if w := truncateWarning(result, "测试", cfg.MaxTokens); w != "" && !tBatched {
			fmt.Println(w)
		}
		if !tBatched && xerr != nil {
			fmt.Printf("  ⚠️ 提取失败: %v\n", xerr)
			if testRound >= cfg.MaxTestRounds {
				osWriteFile(filepath.Join(dir, "03-验证", "测试失败现场.md"), []byte("## 提取失败（模型连续未输出 === FILE: 代码块）\n\n模型可能被超长上下文压垮或输出了解释性散文。\n\n【上一版测试输出】\n"+lastTestOutput(target)), 0o644)
				return fmt.Errorf("测试轮次耗尽仍无法提取文件；现场已存 03-验证/测试失败现场.md")
			}
			// R5：提取失败=上轮上下文压垮输出，重试必须比失败轮更瘦——只附上一版测试+其 import 的实现
			slim, nSlim := slimTestMaterials(target, "", 50000)
			fmt.Printf("  💊 瘦身重试材料：%d 个文件（不再全量塞实现）\n", nSlim)
			user = spec + "\n\n【上一版测试及其依赖的实现（瘦身材料）】\n" + slim + "\n\n" + fmt.Sprintf(rootCauseTpl, "输出格式错误: "+xerr.Error())
			user = appendHumanNotes(dir, user)
			system = testFixSystem
			continue
		}
		if tBatched {
			writeProjectConfig(target, cfg)
		} else {
			// R7：先执行模型标记的删除（重组场景老文件必须能删，否则 redeclared）
			ApplyDeletesGuarded(target, ExtractDeletes(result.Content, target), files)
			if err := WriteExtracted(files, target); err != nil {
				return err
			}
			writeProjectConfig(target, cfg)
		}

		// V1.8.1：goframe-vite 档在跑测试前先确定性构建前端（npm install+build，npmmirror 源）
		if cfg.Framework == "goframe-vite" {
			if feBuildOK, feBuildOut := buildFrontend(target); !feBuildOK {
				fmt.Printf("  ❌ 前端构建失败\n")
				if testRound >= cfg.MaxTestRounds {
					osWriteFile(filepath.Join(dir, "03-验证", "前端构建失败现场.md"), []byte(feBuildOut), 0o644)
					return fmt.Errorf("前端构建连续失败；现场已存 03-验证/前端构建失败现场.md")
				}
				fb := "\n\n【前端 npm 构建失败，修复 web/ 工程使 npm run build 通过】\n\n" + tailLines(feBuildOut, 120)
				user = spec + "\n\n【web 前端工程文件】\n" + snapshotDir(target, "web") + "\n\n" + fmt.Sprintf(rootCauseTpl, fb)
				user = appendHumanNotes(dir, user)
				system = implFixSys
				continue
			}
			fmt.Printf("  ✅ 前端 npm 构建通过\n")
		}

		res := RunTests(target, cfg.Race)
		if !res.Passed {
			// R12：机械自愈先行——go build 不编译测试文件，build 阶段的 import 自愈够不到
			// 测试文件（b2c-admin 实锤：undefined: httptest/sync/atomic 只在 go test 暴露）；
			// 纯机械错误不该烧模型外科手术次数
			// R18：循环自愈——缺多个 import 时 vet 首错即停（探针实锤），单轮修不完
			for h := 0; h < 3; h++ {
				fixed, _ := AutoFixMechanical(target, res.Output)
				if !fixed {
					break
				}
				fmt.Printf("  🔧 测试编译错误机械自愈（第 %d 轮）\n", h+1)
				res = RunTests(target, cfg.Race)
				if res.Passed {
					break
				}
			}
		}
		if !res.Passed {
			// V1.5：测试文件的编译类错误先外科手术（不消耗测试轮次）；断言失败走修复轮
			for s := 0; s < 2; s++ {
				passed, _ := SurgicalPatch(target, client, res.Output)
				if !passed {
					break // 无行号错误（多为断言失败）或修补未返回片段
				}
				fmt.Printf("  🩹 局部修补已过编译，重新跑测试\n")
				res = RunTests(target, cfg.Race)
				if res.Passed {
					fmt.Printf("  ✅ 第 %d 次局部修补后 go test 通过（未消耗测试轮次）\n", s+1)
					break
				}
			}
		}
		missing := testACoverage(target, aList)
		feRequired := strings.HasPrefix(cfg.Framework, "goframe") // V1.8：goframe 系轮次前端层为硬产物（含 goframe-vite）
		feOK, feMsg := true, ""
		if feRequired {
			feOK, feMsg = checkFrontend(target, spec)
		}
		// V1.9.1：项目完整性门槛——测试绿≠交付（b2c-admin 判语："我要看到的是完整的项目"）
		complete, compGaps := checkProjectCompleteness(target, cfg)
		if res.Passed && len(missing) == 0 && feOK && complete {
			if feRequired {
				fmt.Printf("  ✅ 前端产物校验：%s\n", feMsg)
			}
			fmt.Printf("  ✅ 项目完整性校验通过（分层/入口/测试齐全）\n")
			fmt.Printf("  ✅ go test 通过（coverage %s, race=%v），A 标准覆盖完整（%d 条）\n", res.Coverage, res.RaceUsed, len(aList))
			state.Build = BuildStats{Green: true, Coverage: res.Coverage, ImplRounds: implRound, TestRounds: testRound, FrontendOK: feRequired}
			state.Stage = "verified"
			saveState(dir, state)
			printProjectTree(target)
			fmt.Printf("\n✅ 研发循环收敛：实现 %d 轮 + 测试 %d 轮\n下一步：devflow audit（独立审查）→ devflow mutate（弄坏变红）→ devflow report\n", implRound, testRound)
			return nil
		}
		if !complete {
			fmt.Printf("  ❌ 项目完整性校验未通过：%s\n", strings.Join(compGaps, "；"))
		}
		if res.Passed {
			fmt.Printf("  ⚠️ go test 通过，但 %d 条 A 标准无测试标注：%s\n", len(missing), strings.Join(missing, "、"))
		} else {
			fmt.Printf("  ❌ go test 未通过\n")
		}
		if testRound >= cfg.MaxTestRounds {
			scene := res.Output
			if len(missing) > 0 {
				scene += "\n\n【验收标准覆盖缺口】" + strings.Join(missing, "、")
			}
			if !complete {
				scene += "\n\n【项目完整性缺口】" + strings.Join(compGaps, "；")
			}
			fmt.Printf("%s\n", tailLines(scene, 40))
			osWriteFile(filepath.Join(dir, "03-验证", "测试失败现场.md"), []byte(scene), 0o644)
			state.Build = BuildStats{Green: false, ImplRounds: implRound, TestRounds: testRound}
			saveState(dir, state)
			return fmt.Errorf("测试轮次耗尽（%d）——当前 02-研发/ 是未完成残缺项目（不可当交付物）；失败现场已存 03-验证/测试失败现场.md，此时应人工介入", cfg.MaxTestRounds)
		}
		// V1.7.4：轨迹/升级区/错误码信号全部无条件注入（回归教训：曾把 failTrajectory
		// 门控在覆盖缺口非空之下——A 覆盖完整时升级区消失，模型收不到"强制修实现"指令，
		// 于是实现错却一直修测试，3 轮打地鼠耗尽）
		fb := testFailureFeedback(res.Output, missing, failHist)
		if !feOK {
			fb += "\n\n【前端产物校验未通过】" + feMsg + "\n（修复 web/ 前端文件，接口路径以操典第 2 节为准；禁止为了让校验通过而删除页面功能）"
		}
		if !complete {
			fb += "\n\n【项目完整性校验未通过】" + strings.Join(compGaps, "；") + "\n（补齐缺失的分层目录/入口/测试——交付物必须是可以 go run 的完整项目）"
			if missing := extractMissingPackages(res.Output, goModulePath(target)); len(missing) > 0 {
				fmt.Printf("  📦 确定性缺包清单（%d 个）: %s\n", len(missing), strings.Join(missing, ", "))
				fb += "\n\n【缺失包清单（必须为以下每个包补齐完整 .go 文件）】\n" + strings.Join(prefixLines(missing, "- "), "\n")
			}
		}
		// R5 分流：结构缺口（缺分层）→ implFix 全量实现（不塞测试，重组任务以实现为对象）；
		// 纯行为失败 → testFix 瘦身材料（失败测试+其依赖实现），不再三合一全量塞
		if !complete {
			user = spec + "\n\n【当前实现（全量，重组进 GoFrame 分层；测试无需输出）】\n" + implOnlyMaterials(target) + "\n\n" + fmt.Sprintf(rootCauseTpl, fb)
			user = appendHumanNotes(dir, user)
			system = implFixSys
		} else {
			slim, nSlim := slimTestMaterials(target, res.Output, 50000)
			fmt.Printf("  💊 瘦身修复材料：%d 个文件\n", nSlim)
			user = spec + "\n\n【失败测试及其依赖的实现（瘦身材料）】\n" + slim + "\n\n" + fmt.Sprintf(rootCauseTpl, fb)
			user = appendHumanNotes(dir, user)
			system = testFixSystem
		}
	}
}

func implStageName(r int) string {
	if r == 1 {
		return "impl"
	}
	return "implfix"
}
func testStageName(r int) string {
	if r == 1 {
		return "tests"
	}
	return "testfix"
}

// snapshotDir 把 target 下某个子目录（含嵌套）的全部文件拼成带 FILE 标记的文本
func snapshotDir(target, sub string) string {
	var b strings.Builder
	root := filepath.Join(target, sub)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "node_modules" || d.Name() == "dist" {
			if d != nil && d.IsDir() && (d.Name() == "node_modules" || d.Name() == "dist") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(target, path)
		b.WriteString("=== FILE: " + filepath.ToSlash(rel) + " ===\n```\n" + mustRead(path) + "\n```\n\n")
		return nil
	})
	return b.String()
}

func prefixLines(items []string, prefix string) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = prefix + s
	}
	return out
}

// itoa 薄封装
func itoa(n int) string { return strconv.Itoa(n) }

// batchTitle 批次标题（终端显示用）
func batchTitle(i int) string {
	if i == 0 {
		return "数据与基础设施层（api/model/dao/middleware/consts/errcode）"
	}
	return "业务与接口层+交付物（service/logic/controller/cmd/main/README/schema）"
}

// implBatchScopes R16：首轮两批的输出范围指令。
// 批 1 数据与基础设施层（类型与依赖根基），批 2 业务与接口层+交付物；
// 每批独立调用各自享受 8 段续写，单批 20~25 文件约 35k tokens，8 段内安全
func implBatchScopes(cfg Config) []string {
	common := "（研发任务）按冻结操典实现项目。**本轮输出范围限定如下，范围外文件一律禁止输出**：\n\n"
	if strings.Contains(cfg.Framework, "vite") {
		return []string{
			common + "第 1 批——仅输出：api/ 全部 DTO、internal/model/、internal/dao/、internal/middleware/ 全部子包、internal/consts/、internal/errcode/。logic/service/controller/cmd/main/README/schema 由下一批输出，本轮禁止。",
			common + "第 2 批——第 1 批已产出（api/、internal/model、internal/dao、internal/middleware、internal/consts、internal/errcode——类型与常量以已落盘版本为准，禁止重输出）。本轮仅输出：internal/service/、internal/logic/、internal/controller/（含 ctlkit 辅助包）、internal/cmd/、main.go、README.md、schema.sql。",
		}
	}
	return []string{
		common + "第 1 批——仅输出：api/ 全部 DTO、internal/model/、internal/dao/、internal/middleware/ 全部子包、internal/consts/、internal/errcode/。logic/service/controller/cmd/main 由下一批输出，本轮禁止。",
		common + "第 2 批——第 1 批已产出（api/、internal/model、internal/dao、internal/middleware、internal/consts、internal/errcode——类型与常量以已落盘版本为准，禁止重输出）。本轮仅输出：internal/service/、internal/logic/、internal/controller/、internal/cmd/、main.go。",
	}
}

// testBatchScopes R18：test 首轮两批——按层拆，单批 15~20 个测试文件在续写安全区
func testBatchScopes(cfg Config) []string {
	common := "（测试任务）为已实现的项目编写测试。**本轮输出范围限定如下，范围外文件一律禁止输出**：\n\n"
	if strings.Contains(cfg.Framework, "vite") {
		return []string{
			common + "第 1 批——仅输出 internal/logic/、internal/service/、internal/dao/、internal/middleware/ 各包的 _test.go（业务规则与数据层测试，覆盖对应 A 标准）。",
			common + "第 2 批——仅输出 internal/controller/、internal/cmd/、api/ 各包的 _test.go（接口契约/路由/启动测试，覆盖对应 A 标准）。已产出的测试文件以落盘版本为准，禁止重输出。",
		}
	}
	return []string{
		common + "第 1 批——仅输出 internal/logic/、internal/service/、internal/dao/ 各包的 _test.go。",
		common + "第 2 批——仅输出 internal/controller/、internal/cmd/ 各包的 _test.go。已产出的测试文件以落盘版本为准，禁止重输出。",
	}
}

// snapshotCode 把 target 下全部 .go 文件拼成带 FILE 标记的文本（喂给修复轮/审查）
func snapshotCode(target string) string {
	var b strings.Builder
	_ = filepath.WalkDir(target, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(target, path)
		b.WriteString("=== FILE: " + filepath.ToSlash(rel) + " ===\n```go\n")
		b.WriteString(mustRead(path))
		b.WriteString("\n```\n\n")
		return nil
	})
	return b.String()
}

func lastTestOutput(target string) string {
	// 上一版测试 = 当前目录里的 *_test.go
	var b strings.Builder
	_ = filepath.WalkDir(target, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(target, path)
		b.WriteString("=== FILE: " + filepath.ToSlash(rel) + " ===\n```go\n")
		b.WriteString(mustRead(path))
		b.WriteString("\n```\n\n")
		return nil
	})
	if b.Len() == 0 {
		return "（上一版测试不存在）"
	}
	return b.String()
}

// frameworkSystems 按配置选择提示词组（V1.7 框架模式：stdlib 默认 / goframe）
// V1.7.1：配置了 mysql/redis 时给实现提示词追加数据访问约束（配置在 config.yaml，代码禁止硬编码）
func frameworkSystems(cfg Config) (implSys, implFixSys, testSys string) {
	if cfg.Framework == "goframe" {
		implSys := implSystemGoFrame
		if cfg.Mysql.Host != "" || cfg.Redis.Host != "" {
			implSys += dataAccessRuleGoFrame
			// V1.8：操典含存储设计节（ddl_spec 已配置）时追加建库建表自举 + dao/model 分层约束
			if cfg.DDLSpec != "" {
				implSys += ddlRuleGoFrame
			}
		}
		// V1.8：goframe 轮默认产出前端页面（接口契约与操典强一致，校验器确定性比对）
		// V1.8.1：goframe-vite 档 = 真 npm 工程（Vite+Vue3），流水线确定性构建
		if cfg.Framework == "goframe-vite" {
			implSys += frontendRuleGoFrameVite
		} else {
			implSys += frontendRuleGoFrame
		}
		if strings.TrimSpace(cfg.PromptExtra) != "" {
			implSys += "\n\n【项目级额外约束（devflow.json prompt_extra，最高优先级）】\n\n" + cfg.PromptExtra
		}
		return implSys, implFixSystemGoFrame, testSystemGoFrame
	}
	implSys, implFixSys, testSys = implSystem, implFixSystem, testSystem // 命名返回值：赋值而非声明
	if strings.TrimSpace(cfg.PromptExtra) != "" {
		extra := "\n\n【项目级额外约束（devflow.json prompt_extra，最高优先级）】\n\n" + cfg.PromptExtra
		implSys += extra
		implFixSys += extra
		testSys += extra
	}
	return implSys, implFixSys, testSys
}

// ensureGoMod V1.9.1：go.mod 由流水线托管——不存在则生成（含 gf 依赖要求），存在则仅保证 lang 版本 ≥1.22
func ensureGoMod(target string, cfg Config) {
	path := filepath.Join(target, "go.mod")
	if cfg.Framework != "goframe" && cfg.Framework != "goframe-vite" {
		return
	}
	if raw, err := os.ReadFile(path); err == nil {
		// 已存在：强制 lang 版本 ≥1.22（b2c-admin 教训：模型写 1.21 配 go1.23 语法）
		fixed := goModLangRe.ReplaceAllString(string(raw), "go 1.22")
		if fixed != string(raw) {
			_ = osWriteFile(path, []byte(fixed), 0o644)
			fmt.Println("  🔧 go.mod lang 版本已提升至 1.22（代码语法兼容性保障）")
		}
		return
	}
	deps := ""
	if cfg.Framework == "goframe" || cfg.Framework == "goframe-vite" {
		deps = "\n\trequire (\n\t\tgithub.com/gogf/gf/contrib/drivers/mysql/v2 v2.10.7\n\t\tgithub.com/gogf/gf/v2 v2.10.7\n\t)"
	}
	mod := "module " + filepath.Base(target) + "\n\ngo 1.22" + deps + "\n"
	_ = osWriteFile(path, []byte(mod), 0o644)
	fmt.Println("  📦 go.mod 已由流水线生成（go 1.22 起）")
}

var goModLangRe = regexp.MustCompile(`(?m)^go \d+\.\d+(\.\d+)?$`)

// failTrajectory V1.7.2：从 go test 输出提取 --- FAIL: 测试名，跨轮累积。
// 连续失败≥2轮的测试进"升级区"——禁止再微调断言，按实现与规格语义冲突处理
// （实测教训 2026-12-23：测试修复轮全量重写 10 文件=方差爆炸不收敛）
func failTrajectory(hist map[string]int, lastOutput string) string {
	for _, line := range strings.Split(lastOutput, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "--- FAIL: ") {
			name := strings.TrimSpace(strings.TrimPrefix(line, "--- FAIL: "))
			if name != "" {
				hist[name]++
			}
		}
	}
	if len(hist) == 0 {
		return ""
	}
	var rep, stuck []string
	for n, c := range hist {
		rep = append(rep, n)
		if c >= 2 {
			stuck = append(stuck, fmt.Sprintf("%s（已连续失败%d轮）", n, c))
		}
	}
	sort.Strings(rep)
	sort.Strings(stuck)
	out := "【历史失败轨迹】历次失败过的测试：" + strings.Join(rep, "、")
	if len(stuck) > 0 {
		out += "\n【升级区】" + strings.Join(stuck, "、") + "——同一测试连续失败2轮以上，禁止再微调它的断言；必须按'实现与规格语义冲突'归因：以规格最小语义重写对应实现文件（只改与根因直接相关的代码），或在归因注释里写清规格依据"
	}
	out += "\n【本轮修复范围约束】只修上列失败测试涉及的文件；没在失败清单里的测试文件与其对应实现禁止重写（避免大重写引入新问题）"
	return out
}

// testFailureFeedback 组装测试失败轮的完整反馈（V1.7.4）：
// 报错原文 + 覆盖缺口（如有）+ 失败轨迹/升级区（无条件）+ 错误码冲突信号（如命中）
func testFailureFeedback(lastOutput string, missing []string, hist map[string]int) string {
	fb := lastOutput
	if len(missing) > 0 {
		fb += "\n\n【验收标准覆盖缺口】以下 A 标准在测试文件中没有任何 // A<编号> 标注，必须补充对应测试：" + strings.Join(missing, "、")
	}
	if t := failTrajectory(hist, lastOutput); t != "" {
		fb += "\n\n" + t
	}
	if s := codeConflictSignal(lastOutput); s != "" {
		fb += "\n\n" + s
	}
	return fb
}

// codeConflictSignal V1.7.4：确定性检测"同一错误码在多处失败中作为非预期实际值出现"。
// 实战教训（购物车 V1.7.3 本地轮）：实现把超限类错误统一编成 42900（操典仅定义它为限流码），
// 4 处失败同一 got 码——这是实现侧缺陷的强信号，Flash 档模型靠自己对规格抓不住，须确定性点破。
func codeConflictSignal(lastOutput string) string {
	re := regexp.MustCompile(`want (\d+)(?:/(\d+))?, got (\d+)(?:/(\d+))?|unexpected code: (\d+)|failed: (\d+)`)
	counts := map[string]int{}
	for _, m := range re.FindAllStringSubmatch(lastOutput, -1) {
		switch {
		case m[5] != "" || m[6] != "":
			code := m[5]
			if code == "" {
				code = m[6]
			}
			counts[code]++
		default:
			if m[3] != "" {
				counts[m[3]]++
			}
			if m[4] != "" {
				counts[m[4]]++
			}
		}
	}
	var hits []string
	for code, n := range counts {
		if n >= 3 {
			hits = append(hits, fmt.Sprintf("%s×%d", code, n))
		}
	}
	if len(hits) == 0 {
		return ""
	}
	sort.Strings(hits)
	return "【确定性信号】错误码 " + strings.Join(hits, "、") + " 在本轮失败清单中多次作为非预期实际值出现。同一实现缺陷通常只暴露为一种错误码：对照操典错误码表核对实现侧——若该码在操典中的定义与失败场景不符（例：把数量/容量超限编成限流码），这是实现缺陷，必须修实现文件；禁止改测试断言迁就。"
}
